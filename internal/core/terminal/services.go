package terminal

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

// ServiceOwner operates only on the authenticated owner connection.
type ServiceOwner interface {
	ListServices(context.Context, launcher.ServicesList) (launcher.ServicesListResult, error)
	ChangeServices(context.Context, uuid.UUID, launcher.ServicesChange) (launcher.ServicesChangeResult, error)
	PreviewTools(context.Context, launcher.ToolsPreview) (launcher.ToolsPreviewResult, error)
}

const servicesUsage = "Use /services, /services connect NAME HTTPS_ENDPOINT CREDENTIAL_TARGET, /services look NAME [ACTION] or /services disconnect NAME. Nothing was sent."

// Double quotes delimit one word. Preserve spaces and backslashes within it,
// as for registered project and folder names. No shell expansion or escapes.
func serviceWords(s string) ([]string, bool) {
	if !utf8.ValidString(s) {
		return nil, false
	}
	var words []string
	for s = strings.TrimSpace(s); s != ""; s = strings.TrimSpace(s) {
		var word string
		if s[0] == '"' {
			var ok bool
			word, s, ok = strings.Cut(s[1:], `"`)
			if !ok || s != "" && strings.IndexFunc(s, unicode.IsSpace) != 0 {
				return nil, false
			}
		} else if i := strings.IndexFunc(s, unicode.IsSpace); i >= 0 {
			word, s = s[:i], s[i:]
		} else {
			word, s = s, ""
		}
		if word == "" || strings.Contains(word, `"`) {
			return nil, false
		}
		words = append(words, word)
	}
	return words, true
}

func serviceName(s string) bool {
	return len(s) <= 32 && serviceAction(s) && !strings.Contains(s, ".") && unicode.IsLetter(rune(s[0]))
}

func serviceAction(s string) bool {
	return len(s) > 0 && len(s) <= 128 && !strings.ContainsFunc(s, func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("._-", c))
	})
}

func looksLikeCredential(s string) bool {
	s = strings.TrimSpace(s)
	// One prefix is split so that a secret scanner doesn't take this list for a key.
	for _, prefix := range []string{"Bearer ", "sk-", "ghp_", "gho_", "github" + "_pat_", "lin_api_", "fmu1-", "eyJ"} {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	letters, digits := 0, 0
	for _, c := range s {
		switch {
		case unicode.IsLetter(c):
			letters++
		case unicode.IsDigit(c):
			digits++
		default:
			letters, digits = 0, 0
		}
		if letters > 0 && digits > 0 && letters+digits >= 24 {
			return true
		}
	}
	return false
}

func serviceListJob(q launcher.ServicesList) job {
	return job{command: session.Command{Operation: "services.list", Arguments: q}}
}

func serviceChangeJob(q launcher.ServicesChange) job {
	return job{command: session.Command{Operation: "services.change", CommandID: uuid.NewV7(), Arguments: q}}
}

func (r *runner) servicesLine(rest string) {
	f, ok := serviceWords(rest)
	if !ok {
		r.window(servicesUsage)
		return
	}
	if len(f) == 0 || len(f) == 1 && f[0] == "list" {
		r.pending = append(r.pending, serviceListJob(launcher.ServicesList{}))
		return
	}
	if len(f) >= 4 && f[0] == "connect" && looksLikeCredential(strings.Join(f[3:], " ")) {
		r.window("Use the name of a Windows Generic Credential, not its value. Save the token in Windows Credential Manager outside chat. Never paste the token here. Nothing was sent.")
		return
	}
	if len(f) < 2 || !serviceName(f[1]) {
		r.window(servicesUsage)
		return
	}
	q := launcher.ServicesChange{Action: f[0], Name: f[1]}
	switch {
	case q.Action == "connect" && len(f) == 4:
		q.ServiceID, q.Endpoint, q.CredentialTarget = uuid.NewV7(), f[2], f[3]
	case q.Action == "look" && len(f) == 3 && serviceAction(f[2]):
		q.Tool = f[2]
	case (q.Action == "look" || q.Action == "disconnect") && len(f) == 2:
	default:
		r.window(servicesUsage)
		return
	}
	if r.unknownService != nil {
		r.window("The earlier /services command is still unanswered; nothing new was sent. Type /reconnect to find out.")
		return
	}
	changing := func(j job) bool { return j.command.Operation == "services.change" || j.serviceLookup != nil }
	if r.running != nil && changing(*r.running) || slices.ContainsFunc(r.pending, changing) {
		r.window("This window is already changing a connection. Wait for the reply; nothing new was sent.")
		return
	}
	if q.Action == "connect" {
		r.pending = append(r.pending, serviceChangeJob(q))
		return
	}
	// Resolve the ID before submission. A later reconnect by the same name
	// cannot redirect this operation, or a lost-reply check, to a new account.
	j := serviceListJob(launcher.ServicesList{})
	j.serviceLookup = &q
	r.pending = append(r.pending, j)
}

func (j job) serviceJob() bool {
	switch j.command.Arguments.(type) {
	case launcher.ServicesList, launcher.ServicesChange, launcher.ToolsPreview:
		return true
	}
	return false
}

func (j job) runService(ctx context.Context) (any, error) {
	owner := j.connection.Services
	if owner == nil {
		return nil, ErrConfig
	}
	switch q := j.command.Arguments.(type) {
	case launcher.ServicesList:
		return owner.ListServices(ctx, q)
	case launcher.ServicesChange:
		return owner.ChangeServices(ctx, j.command.CommandID, q)
	default:
		return owner.PreviewTools(ctx, q.(launcher.ToolsPreview))
	}
}

func (r *runner) lostService(j job) {
	id := j.command.Arguments.(launcher.ServicesChange).ServiceID
	a := &launcher.ToolsAttempt{CommandID: j.command.CommandID, ConnectionID: j.connection.ConnectionID}
	r.unknownService = &launcher.ServicesList{ServiceID: id, Attempt: a}
	m := j.metadata(session.CommandResult{})
	m.id("service_id", id)
	m.id("connection_id", a.ConnectionID)
	r.servicesNotice(m, "outcome=unknown", "No reply was received, so it is unknown whether the connection changed. Type /reconnect to find out; this window won't send the command again.")
}

func (r *runner) servicesNotice(m message, log, text string) {
	if r.cfg.Format == Log {
		r.logMessage(m, m.ids, "services", log+m.extra+" "+text)
	} else {
		r.report(m, text)
	}
}

func (r *runner) serviceResult(j job, result session.CommandResult, err error) {
	m := j.metadata(result)
	if err != nil {
		code := launcher.Code(r.code(err))
		q, _ := j.command.Arguments.(launcher.ServicesList)
		switch {
		case q.Attempt != nil:
			r.window("The earlier /services command couldn't be checked, so its result is still unknown. Type /reconnect to look again.")
		case errors.Is(err, ErrConfig):
			r.window("This command isn't available here; nothing was sent. Open a new terminal window.")
		case j.mutation() && code != launcher.NotReady:
			r.lostService(j)
		default:
			r.servicesNotice(m, "code="+string(code), r.advice(&m, string(code))+" No service action was sent.")
		}
		return
	}
	switch q := j.command.Arguments.(type) {
	case launcher.ToolsPreview:
		if j.giveEpoch == r.giveEpoch {
			r.servicePreview(m, q, result.Data.(launcher.ToolsPreviewResult))
		}
	case launcher.ServicesList:
		page := result.Data.(launcher.ServicesListResult)
		if change := j.serviceLookup; change != nil {
			for _, row := range page.Rows {
				if strings.EqualFold(row.Name, change.Name) {
					change.Name, change.ServiceID = row.Name, row.ServiceID
					r.pending = slices.Insert(r.pending, 0, serviceChangeJob(*change))
					return
				}
			}
			r.serviceRefused(m, "service_unknown", change.Name, change.Tool)
			return
		}
		if q.Attempt != nil {
			m.id("command", q.Attempt.CommandID)
			m.id("connection_id", q.Attempt.ConnectionID)
			m.id("service_id", q.ServiceID)
			var text string
			switch page.AttemptState {
			case "applied":
				text = "The earlier /services command was applied."
				r.unknownService = nil
			case "not_applied":
				text = "The earlier /services command wasn't applied; nothing changed. Repeat it if you still want it."
				r.unknownService = nil
			default:
				text = "The earlier /services command is still being decided; nothing new was sent. Type /reconnect to look again."
			}
			r.servicesNotice(m, "attempt_state="+page.AttemptState, text)
		}
		if len(page.Rows) == 0 {
			r.window("No online services are connected. " + servicesUsage)
		}
		for _, row := range page.Rows {
			m := message{}
			m.id("service_id", row.ServiceID)
			text := escape(row.Name) + " is connected."
			if row.Disabled != "" {
				text = disabledService(row)
			}
			r.servicesNotice(m, "connected=true", text)
		}
	case launcher.ServicesChange:
		v := result.Data.(launcher.ServicesChangeResult)
		m.id("service_id", q.ServiceID)
		m.sequence("receipt", v.Sequence)
		if v.Cause != "" {
			r.serviceRefused(m, v.Cause, q.Name, q.Tool)
			return
		}
		name := escape(q.Name)
		var text string
		switch q.Action {
		case "connect":
			text = name + " is connected. No agent has been given access. /services look " + name + " shows its actions; /tools gives access."
		case "disconnect":
			text = name + " is disconnected. Its rights no longer authorize calls. History remains; the credential was not deleted or revoked at the service. An action already in flight may still happen.\nThe saved Windows credential was not deleted."
		case "look":
			m.extra += " catalogue_sha256=" + string(v.Catalogue)
			var b strings.Builder
			b.WriteString(name + " — service-supplied descriptions, untrusted. Unclassified actions count as changing.")
			for _, entry := range v.Entries {
				label := "unclassified"
				if entry.ReadOnlyHint {
					label = "claims reading"
				}
				fmt.Fprintf(&b, "\nuntrusted | %s revision %d: %s", serviceQuote(entry.Name, 128), entry.Revision, label)
			}
			if v.Descriptor != "" {
				b.WriteString("\nuntrusted | " + serviceQuote(v.Descriptor, 4096))
			}
			text = b.String()
		}
		r.servicesNotice(m, "action="+q.Action, text)
	}
}

func serviceQuote(value string, limit int) string {
	if len(value) <= limit {
		return strconv.Quote(value)
	}
	for !utf8.RuneStart(value[limit]) {
		limit--
	}
	return strconv.Quote(value[:limit]) + fmt.Sprintf(" (cut after %d bytes)", limit)
}

func disabledService(row launcher.ServiceConnection) string {
	return escape(row.Name) + " is unavailable: its Windows credential could not be loaded. " + serviceReason(row.Disabled, row.Name, "") + " Repair the saved credential and restart. No service action was sent."
}

func WriteDisabledService(w io.Writer, row launcher.ServiceConnection) error {
	_, err := fmt.Fprintln(w, disabledService(row))
	return err
}

func (r *runner) disabledServices(rows []launcher.ServiceConnection) {
	for _, row := range rows {
		m := message{}
		m.id("service_id", row.ServiceID)
		r.servicesNotice(m, "cause="+row.Disabled, disabledService(row))
	}
}
