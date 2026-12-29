package terminal

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

func missingLabel(labels *map[uuid.UUID]int, id uuid.UUID, what string) string {
	if *labels == nil {
		*labels = make(map[uuid.UUID]int)
	}
	if (*labels)[id] == 0 {
		(*labels)[id] = len(*labels) + 1
	}
	return fmt.Sprintf("%s unavailable (%d)", what, (*labels)[id])
}

func (r *runner) agentName(id uuid.UUID) string {
	if name := r.names[id]; name != "" {
		return escape(name)
	}
	return missingLabel(&r.missingNames, id, "Agent name")
}

func (r *runner) title(ids lineIDs) string {
	if r.titles[ids.context] == "" {
		return missingLabel(&r.missingTitles, ids.context, "context title")
	}
	return escape(r.displayTitle(ids))
}

func (r *runner) label(ids lineIDs) string {
	if ids.agent == (uuid.UUID{}) && ids.context == (uuid.UUID{}) {
		return "DwarfHarness"
	}
	title := "all contexts"
	if ids.context != (uuid.UUID{}) {
		title = r.title(ids)
	}
	return r.agentName(ids.agent) + ", " + title
}

// Use only for model- or file-chosen values in one of our own sentences.
// Catalogue labels are escaped separately. Never let a path finish the report.
func quoteValue(value string) string {
	if value != "" && !strings.ContainsFunc(value, func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("._-/", c))
	}) {
		return value
	}
	return `"` + strings.ReplaceAll(escape(value), `"`, `\"`) + `"`
}

// report takes fixed words with individually escaped fields. Only the opening
// and help lists can have continuations without a repeated origin label.
func (r *runner) report(m message, text string) {
	if r.cfg.Format == Log {
		r.logMessage(m, m.ids, "message", text)
		return
	}
	label := r.label(m.ids) + ": "
	r.writeService(label + strings.ReplaceAll(text, "\n", "\n"+label+"  ") + "\n")
	r.remember(m)
}

func (r *runner) window(text string) { r.report(message{}, text) }

func (r *runner) logMessage(m message, ids lineIDs, kind, text string) {
	r.logLine(ids, kind, text)
	r.remember(m)
}

// Raw command replies retain their technical content, not the log prefix.
func (r *runner) reply(m message, kind, text string) {
	if r.cfg.Format == Log {
		r.logMessage(m, m.ids, kind, text)
		return
	}
	r.report(m, kind+" "+escape(text))
}

// Mark every physical line, blank lines and rune-aligned pieces included.
// Leave incomplete lines (including a trailing CR) buffered across chunks.
// The returned suffix belongs to the caller. A line's inserted wrap and
// marker are never part of the bytes counted as displayed.
func (r *runner) markedLines(ids lineIDs, marker string, raw []byte, finish bool) []byte {
	prefix := r.label(ids) + " " + marker + ": "
	for len(raw) > 0 {
		n := min(len(raw), liveLineBytes)
		end := bytes.IndexByte(raw[:min(len(raw), n+2)], '\n')
		if end >= 0 && (end <= n || raw[end-1] == '\r') {
			r.writeService(prefix + escape(string(bytes.TrimSuffix(raw[:end], []byte{'\r'}))) + "\n")
			raw = raw[end+1:]
			continue
		}
		if !finish && (len(raw) <= n || len(raw) == n+1 && raw[n] == '\r') {
			break
		}
		if len(raw) > n {
			for n > 0 && !utf8.RuneStart(raw[n]) {
				n--
			}
			if n == 0 {
				n = liveLineBytes
			}
		}
		r.writeService(prefix + escape(string(raw[:n])) + "\n")
		raw = raw[n:]
	}
	return raw
}

func (r *runner) choice(ids lineIDs) string {
	name := r.names[ids.agent]
	title := r.displayTitle(ids)
	if name == "" || title == "" || escape(name) != name || escape(title) != title {
		return ""
	}
	token := name + "/" + title
	selected := r.resolveContext("/context", token, nil)
	if len(selected.matches) != 1 || selected.matches[0] != ids {
		return ""
	}
	return token
}

func (r *runner) choices(list []lineIDs) {
	for _, ids := range list {
		r.report(message{ids: ids}, fmt.Sprintf("/context @%d", r.messages.count+1))
	}
}

func (r *runner) help() {
	var choices []string
	var refs []lineIDs
	for _, a := range r.connection.Agents {
		for _, c := range a.Contexts {
			ids := lineIDs{agent: a.AgentID, context: c.ContextID}
			if choice := r.choice(ids); choice != "" {
				choices = append(choices, choice)
			} else {
				refs = append(refs, ids)
			}
		}
	}
	text := `DwarfHarness: Help
  Type a message to send it to the agent you're talking to.
  /context Agent/Title   talk to another agent or context
  /status                what the current turn is doing, or the last one
  /final                 show the last recorded answer again
  /cancel                stop the running turn
  /land [Agent/Title]    land a context's change if its required checks pass
  /land cancel [Agent/Title]   ask to cancel a running landing
  /tools [Agent]         list rights, or /tools give|take Agent RIGHT [in PROJECT]
                         ` + toolsRightsLine + `
  /tools give Agent read|change folder PATH   give access to an ordinary folder
  /tools take Agent read|change folder [PATH]   omit PATH to take it in every folder
  /tools give Agent web SITE|all   list one site or ask for all public websites
  /services [list] | /services connect NAME HTTPS_ENDPOINT CREDENTIAL_TARGET
  /services look NAME [ACTION] | /services disconnect NAME
  /tools give|take Agent read|change service NAME [ACTION]   name one action to give change
  /tools confirm | /tools cancel   answer the service or all-websites warning in this window
  /tools take Agent web [SITE|all]   omit SITE or all to take every web right
  /tools give Agent search [using MODEL]   search the agent's sites
  /tools take Agent search   take away search, not the sites
  /tools give|take Agent commands   run programs in a sandbox, without network
  /changes [Agent] [before @N]   list the latest 20 folder changes
  /changes @N [before @M]   files changed by command @N
  /restore @N   put back one change or a command's files
  /output @N   read command output or a stored service answer
  /changes clear         drop all kept copies without changing your files
  /continue on Agent 8 30m $2.50   work through assigned tasks within all three limits
  /continue off Agent    finish this turn only; /continue stop Agent cancels it
  /continue resume Agent   go on with what is left
  /continue status [Agent]   show the list and limits; /continue uses the selected agent
  /service Agent         whether an agent's model service is available
  /outages               current provider outages
  /spend                 money spent and money still reserved
  /details [@N]          IDs for a message; /details on adds IDs outside the timeline
  /timeline [details] [@N|JSON]   recent events, newest first; /more goes back further
  /timeline {"from":"2026-01-01","until":"2026-02-01"}   January in UTC for the selected agent
  /cause /output /tasks /storage /export   history and saved output; see /help inspect
  /send JSON             send a raw command
  /reconnect             connect again after the connection is lost
  /shutdown              stop the host; running work is stopped
  /quit                  leave this window; the host keeps running
  An agent allowed to assign tasks can steer what another agent does with that agent's existing rights.
  Giving assignment authority is a trust decision; it does not transfer or increase the receiving agent's permissions or spending limits.
`
	if len(choices) != 0 {
		text += "  Contexts: " + strings.Join(choices, ", ") + "\n"
	}
	r.writeService(text)
	r.remember(message{})
	r.choices(refs)
}

func (r *runner) selectContext(ids lineIDs) {
	if !r.enabled(ids) {
		return
	}
	r.selected = lineIDs{agent: ids.agent, context: ids.context}
	if r.cfg.Format == Log {
		r.say(r.selected, "selected", r.titles[ids.context])
		return
	}
	r.writeService("DwarfHarness: You're now talking to " + r.label(r.selected) + ". Type a message, or /help.\n")
	r.remember(message{ids: r.selected})
}

func (r *runner) eligibility(ids lineIDs, v *session.EligibilityView, changed bool) {
	if v == nil {
		return
	}
	m := message{ids: ids, record: v.ThroughSequence}
	m.id("operation_id", v.OperationID)
	m.sequence("eligibility_version", uint64(v.Version))
	text := eligibilityText(v.State)
	if v.State == "eligible" {
		if changed {
			r.report(m, text)
		}
		return
	}
	if first := v.FirstAction; first != nil {
		m.id("action_id", first.Declaration.ActionID)
		addTurn := func(prefix string, t ledger.EligibilityTurn) {
			m.id(prefix+"context_id", t.ContextID)
			m.id(prefix+"turn", t.TurnID)
			m.id(prefix+"start_command", t.StartCommandID)
			m.id(prefix+"admission_command", t.AdmissionCommandID)
			if t.TaskBinding != nil {
				m.id(prefix+"task", t.TaskBinding.TaskID)
				m.id(prefix+"assignment", t.TaskBinding.AssignmentID)
			}
		}
		addTurn("initial_", first.Declaration.InitialTurn)
		addTurn("permitted_", first.Declaration.PermittedTurn)
		if first.FirstAdmittedTurn != nil {
			addTurn("first_", *first.FirstAdmittedTurn)
		}
		m.sequence("first_accepted", first.FirstAdmittedSequence)
		m.sequence("native", first.NativeSequence)
		m.sequence("bound", first.BoundSequence)
		m.sequence("ending", first.NativeEndingSequence)
		switch first.Disposition {
		case "":
		case "not_admitted":
			text = "Your first action hasn't been accepted yet. Other work is on hold."
		case "admission_refused":
			text = "Your first action was refused. Other work is on hold. Review permissions and your decision."
		case "admitted_unbound", "bound":
			text = "Your first action was accepted, but it may not have finished. Other work is on hold."
		case "terminal":
			text = "Your first action ended. Other work is still on hold."
		default:
			text = "This build can't read first-action progress. Work is on hold. Use a supporting build."
		}
		if first.Disposition == "admission_refused" || first.Disposition == "unsupported" {
			r.report(m, text)
			return
		}
	}
	r.report(m, text+"\n"+holdAdvice)
}

func eligibilityText(state string) string {
	switch state {
	case "eligible":
		return "The hold on new work was released."
	case "first_action_required":
		return "Only your first action can start. Other work is on hold."
	default:
		return "New work is held."
	}
}

func (r *runner) serviceRecovery(v session.ServiceRecovery) {
	if v.UncoveredObservations != 0 || v.RetainedSources != 0 {
		reports := quantity(int64(v.UncoveredObservations), "service report hasn't been processed", "service reports haven't been processed")
		sources := quantity(int64(v.RetainedSources), "source is still in use", "sources are still in use")
		r.window("Service recovery isn't finished: " + reports + " and " + sources + ". Don't delete anything in the colony folder. Restart the host to try again.")
	} else if v.LastErrorClass != "" {
		r.window("Service recovery failed; its result is unknown. Don't delete anything in the colony folder. Restart the host to try again.")
	}
}

func providerName(token string) string {
	switch token {
	case "openai":
		return "OpenAI"
	case "anthropic":
		return "Anthropic"
	default:
		return "The model provider"
	}
}

// A service problem is agent-wide. Only use a context for selection advice
// when the agent's name alone cannot select it unambiguously.
func (r *runner) serviceCommand(m *message) string {
	name := r.names[m.ids.agent]
	matches := r.resolveService([]string{name}).matches
	if name != "" && len(matches) == 1 && matches[0].agent == m.ids.agent && escape(name) == name && !strings.Contains(name, " ") {
		return "/service " + name
	}
	if a := r.agents[m.ids.agent]; a != nil {
		if m.ids.context == (uuid.UUID{}) {
			m.selection = a.Contexts[0].ContextID
		}
		return fmt.Sprintf("/context @%d, then /service", r.messages.count+1)
	}
	return "/outages"
}

func (r *runner) serviceProblem(m message, spec ledger.ServiceCauseSpec, phase string) {
	m.id("credential_scope_id", spec.CredentialScopeID)
	m.id("credential_version", spec.CredentialVersion)
	if phase == "unsupported" {
		r.report(m, "This build can't read a service problem; recovery isn't confirmed. Use a supporting build.")
		return
	}
	command := r.serviceCommand(&m)
	r.report(m, serviceProblemText(spec.Code, spec.Provider, phase, command, r.messages.count+1))
}

func serviceCauseText(code, provider, command string, n uint64) string {
	cause := plainCause(code, command, n, false)
	if provider != "" {
		cause = strings.Replace(cause, "The provider", providerName(provider), 1)
	}
	return cause
}

func serviceProblemText(code, provider, phase, command string, n uint64) string {
	if phase == "ended" {
		return "This outage ended; work wasn't resent. Check " + command + " before sending that work again."
	}
	cause := serviceCauseText(code, provider, command, n)
	prefix := "Service is unavailable: "
	switch phase {
	case "pending":
		prefix = "A service problem isn't confirmed yet: "
	case "start":
		prefix = "Service outage: "
	case "join":
		prefix = "This outage affects this agent: "
	}
	if phase == "pending" && code != "unreachable" && !strings.Contains(cause, command) {
		cause += " See " + command + " before new work."
	}
	if phase != "pending" && code != "unreachable" {
		cause += " Work wasn't resent."
	}
	return prefix + cause
}

// The outage notice and the affected agent's service update can arrive in
// either order. Only a successful passive report counts, never a queued read.
func (r *runner) repeatedOutage(id outageJoin) bool {
	if r.shownOutages == nil {
		r.shownOutages = make(map[outageJoin]bool)
	}
	if r.shownOutages[id] {
		return true
	}
	r.shownOutages[id] = true
	return false
}

func (r *runner) service(v session.ServiceView, explicit bool) {
	ids := lineIDs{agent: v.AgentID}
	for _, group := range []struct {
		phase string
		rows  []session.ServiceCauseView
	}{{"lost", v.Active}, {"pending", v.Pending}, {"unsupported", v.Unsupported}} {
		for _, c := range group.rows {
			if !explicit && group.phase == "lost" && r.repeatedOutage(outageJoin{c.OutageID, v.AgentID, c.Generation}) {
				continue
			}
			m := message{ids: ids, record: v.ThroughSequence}
			m.id("cause_id", c.CauseID)
			m.id("outage_id", c.OutageID)
			m.id("observation_id", c.FirstSource.ObservationID)
			m.sequence("generation", uint64(c.Generation))
			m.sequence("cause_version", uint64(c.CauseVersion))
			m.sequence("member_version", uint64(c.MemberVersion))
			r.serviceProblem(m, c.Cause, group.phase)
		}
	}
	if len(v.Active)+len(v.Pending)+len(v.Unsupported) == 0 {
		m := message{ids: ids, record: v.ThroughSequence}
		if v.State != "available" {
			r.report(m, "Service availability is unknown. Check /outages before new work.")
		} else if explicit {
			r.report(m, "Service is available.")
		}
	}
	r.serviceRecovery(v.Recovery)
}

func (r *runner) outages(j job, list outageListing) {
	for _, row := range list.page.Rows {
		m := message{ids: lineIDs{agent: row.AgentID}, record: list.page.ThroughSequence}
		m.id("outage_id", row.OutageID)
		m.id("cause_id", row.CauseID)
		m.id("begin_notice", row.BeginNoticeID)
		m.id("end_notice", row.EndNoticeID)
		m.sequence("begin", row.BeginSequence)
		m.sequence("end", row.EndSequence)
		m.sequence("generation", uint64(row.Generation))
		for _, id := range row.Members {
			m.id("member", id)
		}
		for _, id := range row.ActiveMembers {
			m.id("active_member", id)
		}
		phase := "start"
		if change, join := j.notice.Data.(ledger.RuntimeServiceAgentChanged); join {
			if change.AgentID != row.AgentID {
				continue
			}
			phase = "join"
		}
		if row.EndNoticeID != (uuid.UUID{}) {
			phase = "ended"
		} else if !row.Active {
			phase = "inactive"
		}
		if row.Unsupported {
			phase = "unsupported"
		}
		id := outageJoin{row.OutageID, row.AgentID, row.Generation}
		if phase == "inactive" || phase == "ended" {
			delete(r.shownOutages, id)
		} else if j.notice.Data != nil && phase != "unsupported" && r.repeatedOutage(id) {
			continue
		}
		if phase == "inactive" {
			command := r.serviceCommand(&m)
			r.report(m, "This agent is no longer affected by this outage. Check "+command+" before sending that work again.")
			continue
		}
		r.serviceProblem(m, row.Cause, phase)
	}
	m := message{record: list.page.ThroughSequence}
	if list.changed {
		r.report(m, "The outage list changed during this read; it's incomplete. Type /outages to read it again.")
	} else if len(list.page.Rows) == 0 && j.notice.Data == nil {
		r.report(m, "This read found no outages.")
	}
}

func (r *runner) refused(j job, result session.CommandResult, err error) {
	m := j.metadata(result)
	code := r.code(err)
	var landingReason string
	var typed interface {
		OwnerRefusal() (launcher.Code, launcher.RefusalDetail, string)
	}
	if errors.As(err, &typed) {
		wire, d, _ := typed.OwnerRefusal()
		code = string(wire)
		if code == "unauthorized" {
			code = "request_unauthorized"
		}
		if _, ok := hostCauses[d.Reason]; ok {
			code = d.Reason
		}
		if strings.HasPrefix(j.command.Operation, "promotion.") || strings.HasPrefix(j.command.Operation, "validation.") {
			if _, known := PromotionCauseFor(d.Reason); known {
				landingReason = d.Reason
			}
		}
		m.id("scope_id", d.ScopeID)
		m.id("route_id", d.RouteID)
		m.id("credential_scope_id", d.CredentialScopeID)
		if d.Reason != "" {
			r.lastRefusal = &launcher.TimelineRow{Kind: "cause", AgentID: j.ids.agent, ContextID: j.ids.context, TurnID: j.ids.turn, Cause: &launcher.InspectionCause{Class: d.Class, Code: d.Reason, Evidence: "live", ScopeKind: d.ScopeKind, ScopeID: d.ScopeID, RouteID: d.RouteID, CredentialScopeID: d.CredentialScopeID, Operation: d.Operation}}
		}
	} else if errors.Is(err, session.ErrEligibilityHeld) {
		code = "held"
	} else if errors.Is(err, session.ErrClosed) {
		code = "closed"
	}
	if j.final {
		text := fmt.Sprintf("The recorded answer couldn't be read. Try /final @%d.", r.messages.count+1)
		if code != "" {
			text = "The recorded answer couldn't be read: " + r.advice(&m, code)
		}
		r.report(m, text)
		return
	}
	if service, ok := j.command.Arguments.(session.ServiceStatus); ok {
		m.ids.context = uuid.UUID{}
		if service.AgentID != (uuid.UUID{}) {
			m.ids.agent = service.AgentID
		}
	}
	if j.command.Operation == "service.outages" {
		m.ids = lineIDs{}
	}
	action := "The command"
	switch j.command.Operation {
	case "message.send":
		action = "The message"
	case "turn.cancel":
		action = "The stop request"
	case "turn.status":
		action = "The status request"
	case "service.status":
		action = "The service request"
	case "service.outages":
		action = "The outage request"
	case "host.shutdown":
		action = "The shutdown request"
	}
	if !j.raw && j.ids.turn != (uuid.UUID{}) && (j.command.Operation == "turn.status" || j.command.Operation == "turn.cancel") {
		if code == "stale_revision" || j.command.Expected == nil {
			m.subject = turnMessage(j.ids).subject
		}
		if m.subject.Kind == "turn" {
			action += fmt.Sprintf(" for turn @%d", r.messages.first(m.subject))
		}
	}
	advice := r.advice(&m, code)
	if landingReason != "" {
		advice = r.landingAdvice(landingReason, r.messages.count+1, m)
	}
	landingRead := j.promotionSweep || j.land != 0 && !j.mutation()
	if landingRead && r.connection.Stopping != nil && r.connection.Stopping() {
		r.report(m, "The host is stopping, so this context's landings couldn't be read. Start the host again when it has stopped.")
		return
	}
	if q, ok := j.command.Arguments.(session.PromotionPrepare); ok && q.Attempt != nil {
		m.subject = launcher.InspectCause{Kind: "command", ID: q.Attempt.RequestID}
		if code == "unavailable" {
			advice = "The host can't read the result. Restart the host first."
		}
		r.report(m, "The earlier landing request couldn't be checked, so its outcome is still unknown: "+advice+" To look again: /reconnect, then "+r.landCommand(j.ids, r.messages.count+1, landRequest))
		return
	}
	if landingRead {
		r.report(m, "This context's landings couldn't be read, so their state is unknown: "+advice+" Type /reconnect to read them again.")
		return
	}
	if j.land == landRequest {
		if code == "stale_revision" {
			advice = r.landingAdvice("land_changed", r.messages.count+1, m)
		} else if landingReason != "land_changed" && landingReason != "land_active" && landingReason != "land_turn_active" {
			advice = "The landing request was refused: " + advice
		}
		r.report(m, advice)
		if v, ok := result.Data.(session.EligibilityView); ok {
			r.eligibility(j.ids, &v, false)
		}
		return
	}
	text := action + " was refused: " + advice
	if j.raw {
		text = j.command.Operation + " refused: " + advice
		if v, ok := result.Data.(session.MutationView); ok && v.State != "" {
			text += "\nrequest " + escape(mutationWitness(v))
		}
	}
	if v, ok := result.Data.(session.MutationView); ok && v.State != "" && v.State != "resolved" {
		text += fmt.Sprintf("\nThe host received this command, but whether it took effect isn't confirmed. Don't send it again; check /cause @%d.", r.messages.count+1)
	}
	r.report(m, text)
	if v, ok := result.Data.(session.EligibilityView); ok {
		r.eligibility(j.ids, &v, false)
	}
}
