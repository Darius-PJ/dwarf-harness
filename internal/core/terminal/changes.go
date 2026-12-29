package terminal

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

// FolderOwner acts for the owner, independently of an agent's current grants.
type FolderOwner interface {
	FolderChanges(context.Context, launcher.FolderChanges) (launcher.FolderChangesResult, error)
	RestoreFolder(context.Context, uuid.UUID, launcher.FolderRestore) (launcher.FolderRestoreResult, error)
	ForgetFolders(context.Context) (launcher.FolderForgetResult, error)
}

func folderQuote(path string) string {
	return `"` + strings.ReplaceAll(escape(path), `"`, `\"`) + `"`
}

// @N here is a durable intent sequence, not a message number in this window.
func changeSequence(s string) int64 {
	digits, ok := strings.CutPrefix(s, "@")
	if !ok {
		return 0
	}
	n, err := strconv.ParseUint(digits, 10, 63)
	if err != nil {
		return 0
	}
	return int64(n)
}

func parseFolderCommand(name string, fields []string) (session.Command, bool) {
	if name == "/restore" {
		if len(fields) == 1 {
			if seq := changeSequence(fields[0]); seq > 0 {
				return session.Command{Operation: "folder.restore", CommandID: uuid.NewV7(), Arguments: launcher.FolderRestore{IntentSequence: seq}}, true
			}
		}
		return session.Command{}, false
	}
	if len(fields) == 1 && fields[0] == "clear" {
		return session.Command{Operation: "folder.forget", Arguments: launcher.FolderForget{}}, true
	}
	var q launcher.FolderChanges
	if len(fields) > 0 && fields[0] != "before" {
		if seq := changeSequence(fields[0]); seq > 0 {
			q.CommandSequence = seq
		} else if fields[0] == "clear" || strings.HasPrefix(fields[0], "@") || !utf8.ValidString(fields[0]) {
			return session.Command{}, false
		} else {
			q.Agent = fields[0]
		}
		fields = fields[1:]
	}
	if len(fields) == 2 && fields[0] == "before" {
		q.BeforeSequence = changeSequence(fields[1])
		if q.BeforeSequence == 0 {
			return session.Command{}, false
		}
	} else if len(fields) != 0 {
		return session.Command{}, false
	}
	return session.Command{Operation: "folder.changes", Arguments: q}, true
}

func (r *runner) folderLine(name string, fields []string) {
	command, ok := parseFolderCommand(name, fields)
	if !ok {
		r.folderMessage(message{}, "outcome=invalid", "Use /changes [Agent|@N] [before @M], /changes clear or /restore @N. Nothing was sent.")
		return
	}
	if restore, ok := command.Arguments.(launcher.FolderRestore); ok {
		n := uint64(restore.IntentSequence)
		b := &r.messages
		// An evicted number inside the span might be a timeline row. Never
		// silently interpret it as an unrelated durable change.
		if b.firstTimeline != 0 && b.firstTimeline <= n && n <= b.lastTimeline {
			if m, found := b.lookup(n); !found || m.timeline == "plain" && m.restore != n {
				r.window(fmt.Sprintf(`@%d is a message in this window, not a change. To put something back, use the number in "/changes".`, n))
				return
			}
		}
	}
	j := job{command: command}
	if j.mutation() {
		changing := func(j job) bool { return j.folder() && j.mutation() }
		if r.unknownRestore != nil {
			r.folderMessage(message{}, "outcome=unknown", "The earlier /restore command is still unanswered; nothing new was sent. Type /reconnect to find out.")
			return
		}
		if r.running != nil && changing(*r.running) || slices.ContainsFunc(r.pending, changing) {
			r.folderMessage(message{}, "outcome=busy", "This window is already restoring a change or clearing copies. Wait for the reply; nothing new was sent.")
			return
		}
	}
	r.pending = append(r.pending, j)
}

func (j job) folder() bool {
	switch j.command.Arguments.(type) {
	case launcher.FolderChanges, launcher.FolderRestore, launcher.FolderForget:
		return true
	}
	return false
}

func (j job) runFolder(ctx context.Context) (any, error) {
	owner := j.connection.Folders
	if owner == nil {
		return nil, ErrConfig
	}
	switch a := j.command.Arguments.(type) {
	case launcher.FolderChanges:
		return owner.FolderChanges(ctx, a)
	case launcher.FolderRestore:
		return owner.RestoreFolder(ctx, j.command.CommandID, a)
	default:
		return owner.ForgetFolders(ctx)
	}
}

func (r *runner) folderMessage(m message, log, text string) {
	if r.cfg.Format == Log {
		r.logMessage(m, lineIDs{}, "changes", log)
	} else {
		r.report(m, text)
	}
}

func (r *runner) lostFolder(j job) {
	m := j.metadata(session.CommandResult{})
	switch a := j.command.Arguments.(type) {
	case launcher.FolderRestore:
		// Keep only the lookup coordinates. Never retain a command to resend.
		r.unknownRestore = &launcher.ToolsAttempt{ConnectionID: j.connection.ConnectionID, CommandID: j.command.CommandID}
		r.folderMessage(m, fmt.Sprintf("operation=folder.restore command_id=%s connection_id=%s intent=%d outcome=unknown", j.command.CommandID, j.connection.ConnectionID, a.IntentSequence), fmt.Sprintf("No reply was received, so it is unknown whether @%d was put back. Type /reconnect to find out; this window won't send the command again.", a.IntentSequence))
	case launcher.FolderForget:
		r.folderMessage(m, "operation=folder.forget outcome=unknown", "It is unknown how many copies were dropped. Check /changes; this window won't send the command again.")
	case launcher.FolderChanges:
		if a.Attempt != nil {
			r.folderMessage(m, fmt.Sprintf("command_id=%s attempt_state=unknown", a.Attempt.CommandID), "The earlier /restore command couldn't be checked, so its result is still unknown. Type /reconnect to look again.")
		} else {
			r.folderMessage(m, "operation=folder.changes outcome=unavailable", "The connection ended before this read finished. Type /reconnect to try again.")
		}
	}
}

func (r *runner) folderResult(j job, result session.CommandResult, err error) {
	m := j.metadata(result)
	q, listing := j.command.Arguments.(launcher.FolderChanges)
	if err != nil {
		code := launcher.Code(r.code(err))
		switch {
		case q.Attempt != nil:
			r.lostFolder(j)
		case errors.Is(err, ErrConfig):
			r.folderMessage(m, "outcome=unavailable", "This command isn't available here; nothing was sent. Open a new terminal window.")
		case code == launcher.RecoveryPending:
			r.folderMessage(m, "outcome=recovery_pending", "The change isn't settled yet. Check /changes before trying again.")
		case !listing && code != launcher.NotReady:
			r.lostFolder(j)
		default:
			r.folderMessage(m, fmt.Sprintf("operation=%s outcome=refused code=%s", j.command.Operation, code), r.advice(&m, string(code)))
		}
		return
	}
	switch v := result.Data.(type) {
	case launcher.FolderChangesResult:
		if q.Attempt != nil {
			r.restoreLookup(m, q.Attempt, v)
		} else if v.CommandUnknown {
			r.folderMessage(m, fmt.Sprintf("command=%d outcome=command_unknown", q.CommandSequence), fmt.Sprintf("@%d isn't a command in a given folder. /changes lists them.", q.CommandSequence))
		} else if v.AgentUnknown {
			r.folderMessage(m, fmt.Sprintf("agent=%q outcome=agent_unknown", q.Agent), unknownToolAgent(q.Agent))
		} else {
			r.showChanges(m, q, v)
		}
	case launcher.FolderRestoreResult:
		n := j.command.Arguments.(launcher.FolderRestore).IntentSequence
		m.sequence("intent", uint64(n))
		m.sequence("change", uint64(v.Sequence))
		r.folderMessage(m, fmt.Sprintf("operation=folder.restore command_id=%s intent=%d result=%s", j.command.CommandID, n, toolsLogList(v)), restoreText(n, v))
	case launcher.FolderForgetResult:
		count := quantity(int64(v.Count), "kept copy", "kept copies")
		r.folderMessage(m, fmt.Sprintf("operation=folder.forget count=%d bytes=%d", v.Count, v.Bytes), fmt.Sprintf("Dropped %s (%s). The files in your folders are untouched. Earlier contents from before now can no longer be put back; renames still can.", count, copySize(v.Bytes)))
	}
}

func (r *runner) restoreLookup(m message, attempt *launcher.ToolsAttempt, v launcher.FolderChangesResult) {
	var text string
	switch v.AttemptOutcome {
	case "applied":
		text = fmt.Sprintf("The earlier /restore command was applied (change @%d).", v.AttemptSequence)
	case "not_found":
		// A grouped restore records only the individual file changes.
		text = "No single-file restore was recorded with that number. For a command, /changes shows what was put back. It's safe to repeat /restore."
	case "not_applied":
		text = "Nothing was put back by that command. Repeat it if you still want it."
	case "unknown":
		text = fmt.Sprintf("It is unknown whether the earlier /restore command went in. Check the file and change @%d in /changes.", v.AttemptSequence)
	case "deciding":
		text = "The earlier /restore command is still being decided; nothing new was sent. Check /changes before trying again."
	}
	r.unknownRestore = nil
	m.id("command", attempt.CommandID)
	r.folderMessage(m, fmt.Sprintf("command_id=%s connection_id=%s attempt_state=%s change=%d", attempt.CommandID, attempt.ConnectionID, v.AttemptOutcome, v.AttemptSequence), text)
}

func copySize(n int64) string {
	if n >= 1<<20 {
		size := strconv.FormatFloat(float64(n)/(1<<20), 'f', 1, 64)
		return strings.TrimSuffix(size, ".0") + " MiB"
	}
	if n == 1 {
		return "1 byte"
	}
	return fmt.Sprintf("%d bytes", n)
}

func (r *runner) showChanges(m message, q launcher.FolderChanges, page launcher.FolderChangesResult) {
	m.sequence("as_of", uint64(page.ThroughSeq))
	if len(page.Rows) == 0 {
		text := "No agent has changed a file in a given folder."
		if q.BeforeSequence != 0 {
			text = "No older changes match."
		} else if q.CommandSequence != 0 {
			text = fmt.Sprintf("Command @%d has no recorded file changes.", q.CommandSequence)
		} else if q.Agent != "" {
			text = escape(q.Agent) + " hasn't changed a file in a given folder."
		}
		r.folderMessage(m, fmt.Sprintf("agent=%q before=%d rows=0", q.Agent, q.BeforeSequence), text)
	}
	for _, row := range page.Rows {
		detail := m
		detail.id("folder_id", row.FolderID)
		detail.sequence("change", uint64(row.Sequence))
		ambiguous := slices.ContainsFunc(page.Rows, func(other launcher.FolderChange) bool {
			return other.FolderID != row.FolderID && strings.EqualFold(other.Folder, row.Folder)
		})
		r.folderMessage(detail, toolsLogList(row), changeText(row, ambiguous))
	}
	text := fmt.Sprintf("Kept copies: %s of %s. /restore @N puts back what change @N replaced.", copySize(page.KeptBytes), copySize(page.LimitBytes))
	if page.NextBefore != 0 {
		command := "/changes"
		if q.Agent != "" {
			command += " " + escape(q.Agent)
		} else if q.CommandSequence != 0 {
			command += fmt.Sprintf(" @%d", q.CommandSequence)
		}
		text += fmt.Sprintf(" %s before @%d shows older ones.", command, page.NextBefore)
	}
	r.folderMessage(m, fmt.Sprintf("through_seq=%d next_before=%d kept_bytes=%d limit_bytes=%d", page.ThroughSeq, page.NextBefore, page.KeptBytes, page.LimitBytes), text)
}

func changeText(row launcher.FolderChange, showPath bool) string {
	var action string
	switch row.Operation {
	case "folder.restore":
		action = fmt.Sprintf("put back @%d (you)", row.RestoreOf)
	case "folder.rename":
		action = "renamed"
	case "folder.delete":
		action = "deleted"
	case "folder.edit":
		action = "edited"
	case "folder.write", "folder.command_change":
		action = "rewrote"
		if row.Created {
			action = "created"
		} else if row.Deleted {
			action = "deleted"
		}
	}
	folder := escape(row.Folder)
	if showPath {
		folder += " (" + folderQuote(row.FolderPath) + ")"
	}
	if row.Operation == "command.run" {
		text := fmt.Sprintf("@%d  %s  %s  command: ", row.Sequence, escape(row.Agent), folder)
		if row.Outcome == "deciding" {
			text += "in progress"
		} else {
			text += fmt.Sprintf("%s changed, %d not returned", quantity(int64(row.Applied), "file", "files"), row.NotReturned)
			if row.Unknown != 0 {
				text += fmt.Sprintf(", %d unknown", row.Unknown)
			}
		}
		return text + fmt.Sprintf(". /changes @%d lists the files.", row.Sequence)
	}
	text := fmt.Sprintf("@%d  %s  %s  %s %s", row.Sequence, escape(row.Agent), folder, action, folderQuote(row.Path))
	if row.NewPath != "" {
		text += " to " + folderQuote(row.NewPath)
	}
	switch row.Outcome {
	case "not_applied":
		text += "  not applied"
	case "unknown":
		text += "  unknown"
	case "deciding":
		text += "  in progress"
	}
	if row.Kept {
		text += "  earlier content kept"
	} else if row.EarlierContent {
		text += "  earlier content no longer kept"
	}
	return text
}

func restoreText(n int64, v launcher.FolderRestoreResult) string {
	row := v.Original
	if row == nil {
		return fmt.Sprintf("@%d isn't a change in a given folder. /changes lists them. Nothing changed.", n)
	}
	if row.Operation == "command.run" {
		text := fmt.Sprintf("Put back %s that command @%d changed in %s.", quantity(int64(v.Restored), "file", "files"), n, escape(row.Folder))
		if v.Unchanged != 0 {
			text += " " + quantity(int64(v.Unchanged), "was", "were") + " already as before."
		}
		if v.NotRestored != 0 {
			text += " " + quantity(int64(v.NotRestored), "was", "were") + fmt.Sprintf(" not put back: changed since, or no longer kept. /changes @%d lists them.", n)
		}
		if v.FoldersMayRemain {
			text += " Any folders it created stay; remove them yourself if you don't want them."
		}
		return text
	}
	file := folderQuote(row.Path) + " in " + escape(row.Folder)
	switch v.Outcome {
	case "applied":
		text := fmt.Sprintf("Put back: %s is as it was before change @%d. This is change @%d; /restore @%d undoes it.", file, n, v.Sequence, v.Sequence)
		if v.FoldersMayRemain {
			text += " Any folders it created stay; remove them yourself if you don't want them."
		}
		return text
	case "unchanged":
		return fmt.Sprintf("Nothing needed putting back: %s is already as it was before change @%d.", file, n)
	case "unknown":
		return fmt.Sprintf("It isn't certain that %s was put back: it was changed again, or can't be read. Look at the file; this is change @%d in /changes.", file, v.Sequence)
	}
	switch v.Reason {
	case "folder_copy_gone":
		return fmt.Sprintf("Nothing was put back: the content from before change @%d is no longer kept. Newer copies needed the room, or the copies were cleared.", n)
	case "folder_conflict":
		text := fmt.Sprintf("Nothing was put back: %s no longer holds what change @%d left. It was changed since, by a later change or outside dwarf-harness. ", file, n)
		if row.Created {
			return text + "Delete it yourself if you want it gone."
		}
		if row.NewPath != "" {
			return text + "Rename it yourself."
		}
		return text + fmt.Sprintf("Undo later changes first, newest first (/changes shows them). To get the earlier content anyway, move or rename the current file away and repeat /restore @%d.", n)
	}
	const prefix = "Nothing was put back: "
	path := folderQuote(row.Path)
	switch v.Reason {
	case "folder_missing":
		return prefix + escape(row.Folder) + " is no longer where it was given."
	case "folder_path_refused":
		return prefix + path + " now goes through a link, or into a place that can't be given."
	case "folder_not_local":
		return prefix + fmt.Sprintf(`%s isn't available locally. In File Explorer choose "Always keep on this device", then repeat /restore @%d.`, file, n)
	case "folder_in_use":
		return prefix + fmt.Sprintf("another program has %s open. Close it and repeat /restore @%d.", path, n)
	case "folder_file_special":
		return prefix + path + " is read-only, encrypted, linked or has permissions of its own."
	case "folder_not_text":
		return prefix + path + " is no longer UTF-8 text of at most 1 MiB."
	default:
		return prefix + "Windows refused the change; the disk may be full."
	}
}
