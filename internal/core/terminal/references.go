package terminal

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

// A message holds coordinates only. The primary subject, not the mere presence
// of a related turn, determines which actions may use this reference.
type message struct {
	number                        uint64
	ids                           lineIDs
	subject                       launcher.InspectCause
	output                        launcher.InspectOutput
	failedRequest, validation     uuid.UUID
	session                       uuid.UUID
	selection                     uuid.UUID // optional enabled context for an agent-wide /service pointer
	contextRevision, turnRevision int64
	record                        uint64
	timeline                      string // source view, only on a registered history row
	restore                       uint64 // durable change or command printed in that row
	extra                         string
}

func (m message) canReadOutput() bool {
	return m.output.Sequence > 0 || m.subject.Kind == "landing" && m.subject.ID != (uuid.UUID{})
}

func turnMessage(ids lineIDs) message {
	m := message{ids: ids}
	if ids.turn != (uuid.UUID{}) {
		m.subject = launcher.InspectCause{Kind: "turn", ID: ids.turn}
	}
	return m
}

func (m *message) id(key string, id uuid.UUID) {
	if id != (uuid.UUID{}) {
		m.extra += " " + key + "=" + id.String()
	}
}

func (m *message) sequence(key string, n uint64) {
	if n != 0 {
		m.extra += fmt.Sprintf(" %s=%d", key, n)
	}
}

func (j job) metadata(result session.CommandResult) message {
	m := turnMessage(j.ids)
	if j.mutation() && j.command.CommandID != (uuid.UUID{}) {
		m.subject = launcher.InspectCause{Kind: "command", ID: j.command.CommandID}
		m.id("command", j.command.CommandID)
	}
	switch a := j.command.Arguments.(type) {
	case session.PromotionRequest:
		m.id("workspace_id", a.WorkspaceID)
		m.id("head", a.Head)
		m.id("restart_from", a.RestartFrom)
	case session.PromotionCancel:
		m.id("landing", a.RequestID)
	case session.PromotionStatus:
		m.id("landing", a.RequestID)
		if a.RequestID != (uuid.UUID{}) {
			m.subject = launcher.InspectCause{Kind: "landing", ID: a.RequestID}
		}
	case session.ValidationStatus:
		m.validation = a.ValidationID
	case session.ValidationCancel:
		m.validation = a.ValidationID
	case session.ValidationRequest:
		m.id("workspace_id", a.WorkspaceID)
		m.id("observation_id", a.Subject.ObservationID)
		m.id("generation_id", a.Subject.GenerationID)
		m.id("landing", a.Subject.RequestID)
	case session.ValidationReproduce:
		m.id("incident_id", a.IncidentID)
		m.sequence("incident_version", uint64(a.ExpectedIncidentVersion))
	}
	if e := j.command.Expected; e != nil {
		m.id("expected_id", e.ID)
		m.sequence("expected_revision", uint64(e.Revision))
	}
	m.sequence("receipt", result.ReceiptSequence)
	m.sequence("effect", result.EffectSequence)
	if v, ok := result.Data.(session.MutationView); ok {
		m.id("request", v.RequestID)
		m.sequence("binding", v.BindingSequence)
		if result.ReceiptSequence == 0 {
			m.sequence("receipt", v.NativeReceiptSequence)
		}
		if result.EffectSequence == 0 {
			m.sequence("effect", v.NativeEffectSequence)
		}
		if v.TurnID != m.ids.turn {
			m.id("request_turn", v.TurnID)
		}
	}
	return m
}

type messageBook struct {
	count, last                 uint64
	firstTimeline, lastTimeline uint64
	recent                      [256]message
	accepted                    []message // successful shorthand awaiting its turn's first report
	verbose                     bool
}

func (b *messageBook) lookup(n uint64) (message, bool) {
	m := b.recent[n%uint64(len(b.recent))]
	return m, n != 0 && m.number == n
}

// The first still-available report of this subject, or the one about to print.
func (b *messageBook) first(subject launcher.InspectCause) uint64 {
	first := b.count + 1
	for i := range b.recent {
		m := &b.recent[i]
		if m.timeline == "" && m.subject == subject && m.number != 0 && m.number < first && b.count+1-m.number < uint64(len(b.recent)) {
			first = m.number
		}
	}
	return first
}

// The command reply and turn event can arrive in either order. Associate a
// successful send with its first report without printing an acknowledgement.
func (r *runner) acceptedMessage(m message) {
	b := &r.messages
	n := b.first(turnMessage(m.ids).subject)
	if n <= b.count {
		item := &b.recent[n%uint64(len(b.recent))]
		item.extra += m.extra
		if b.verbose {
			r.detailLine(item.ids, fmt.Sprintf("More details for @%d:%s", n, m.extra))
		}
		return
	}
	if len(b.accepted) == len(b.recent) {
		b.accepted = b.accepted[1:]
	}
	b.accepted = append(b.accepted, m)
}

func (r *runner) remember(m message) uint64 {
	b := &r.messages
	if m.timeline == "" && m.subject.Kind == "turn" {
		for i, ack := range b.accepted {
			if ack.ids == m.ids {
				m.extra += ack.extra
				b.accepted = append(b.accepted[:i], b.accepted[i+1:]...)
				break
			}
		}
	}
	if a := r.agents[m.ids.agent]; m.timeline == "" && a != nil && m.session == (uuid.UUID{}) {
		m.session = a.SessionID
	}
	if r.connection != nil && m.number == 0 {
		m.id("host_id", r.connection.HostID)
		if status := r.connection.HostStatus; status != nil {
			m.id("colony_id", status.ColonyID)
		}
	}
	// A reply to an inspection is a new report, not another timeline row.
	m.timeline, m.restore = "", 0
	m = b.record(m)
	if b.verbose {
		r.showDetails(m, false, false)
	}
	return m.number
}

// History uses the same bounded book, but neither borrows today's session
// nor satisfies a send waiting for its first live report.
func (b *messageBook) record(m message) message {
	b.count++
	m.number, b.last = b.count, b.count
	b.recent[m.number%uint64(len(b.recent))] = m
	if m.timeline == "plain" {
		if b.firstTimeline == 0 {
			b.firstTimeline = m.number
		}
		b.lastTimeline = m.number
	}
	return m
}

func (b *messageBook) resolve(s string) (message, string) {
	n, err := strconv.ParseUint(strings.TrimPrefix(s, "@"), 10, 64)
	if err != nil || s != fmt.Sprintf("@%d", n) {
		return message{}, "That message isn't available in this window; nothing was sent. Use /help or /timeline."
	}
	if m, ok := b.lookup(n); ok {
		return m, ""
	}
	if b.firstTimeline != 0 && b.firstTimeline <= n && n <= b.lastTimeline {
		return message{}, timelineExpired
	}
	return message{}, fmt.Sprintf("Message @%d isn't available in this window; nothing was sent. Use /help or /timeline.", n)
}

func (r *runner) reference(s string) (message, bool) {
	m, problem := r.messages.resolve(s)
	if problem != "" {
		r.window(problem)
		return message{}, false
	}
	return m, true
}

func (r *runner) wrongKind(m message, subject string) {
	r.report(message{ids: m.ids}, "That message has no "+subject+". Nothing was sent. Use /help for accepted forms.")
}

func outputArtifact(name string) bool {
	return name == "diagnostic" || name == "events" || name == "stdout" || name == "stderr"
}

func (r *runner) inspectReference(name string, fields []string) {
	if name == "/output" && len(fields) == 1 {
		if n := changeSequence(fields[0]); n > 0 {
			// A command number survives closing the window. Capture a possible
			// check/landing reference now, before the message ring can change.
			m, problem := r.messages.resolve(fields[0])
			q := &inspectionCommand{kind: name, commandSequence: n, referenceProblem: problem, localCauses: r.localCauses}
			if m.timeline != "" && (m.output.Artifact == "command" || m.output.Artifact == "service") && !m.canReadOutput() {
				r.wrongKind(m, "stored output")
				return
			}
			if m.canReadOutput() {
				q.origin, q.output = m, m.output
				if m.output.Artifact == "service" || m.timeline != "" && m.output.Artifact == "command" {
					q.commandSequence = 0 // follow the bound output, not a coincidental command number
				}
				if q.output.Artifact == "" {
					q.output.Artifact = "diagnostic"
				}
			}
			r.pending = append(r.pending, job{inspection: q})
			return
		}
	}
	m, ok := r.reference(fields[0])
	if !ok {
		return
	}
	q := &inspectionCommand{kind: name, origin: m, localCauses: r.localCauses}
	switch name {
	case "/output":
		if len(fields) > 2 || len(fields) == 2 && (m.output.Artifact == "service" || m.output.Artifact == "command" || !outputArtifact(fields[1])) {
			r.cause(m.ids, "inspection_invalid_selection", "")
			return
		}
		if !m.canReadOutput() {
			r.wrongKind(m, "check output to inspect")
			return
		}
		q.output = m.output
		if q.output.Artifact == "" {
			q.output.Artifact = "diagnostic"
		}
		if len(fields) == 2 {
			q.output.Artifact = fields[1]
		}
		q.origin.output = q.output
	case "/cause":
		if m.subject.ID == (uuid.UUID{}) {
			r.wrongKind(m, "cause to inspect")
			return
		}
		q.cause = m.subject
	}
	if r.connection.Inspector == nil {
		r.cause(lineIDs{}, "inspection_unsupported_host", "")
		return
	}
	r.pending = append(r.pending, job{ids: m.ids, inspection: q})
}

func (r *runner) timelineReference(ref, view string) {
	m, problem := r.messages.resolve(ref)
	if view == "" {
		if problem != "" {
			r.window(problem)
			return
		}
		if r.connection.Inspector == nil {
			r.cause(lineIDs{}, "inspection_unsupported_host", "")
			return
		}
		text := fmt.Sprintf("@%d agent=%s", m.number, m.ids.agent)
		if m.subject.Kind != "" {
			text += " " + m.subject.Kind + "=" + m.subject.ID.String()
		}
		r.logMessage(m, m.ids, "timeline", text)
	} else {
		if problem != "" {
			if n := changeSequence(ref); n == 0 || ref != fmt.Sprintf("@%d", n) {
				r.timelineLine(timelineSyntax)
			} else {
				r.timelineLine(timelineExpired)
			}
			return
		}
		if r.connection.Inspector == nil {
			r.timelineLine(timelineUnsupported)
			return
		}
		r.timelineLine(fmt.Sprintf("Showing %s, not just message @%d.", historyScope(m.ids.agent), m.number))
	}
	q := &inspectionCommand{kind: "/timeline", origin: m, localCauses: r.localCauses,
		selection: launcher.InspectTimeline{AgentID: m.ids.agent, View: view}}
	r.pending = append(r.pending, job{ids: m.ids, inspection: q})
}

func (r *runner) detailsLine(arg string) {
	switch arg {
	case "on", "off":
		r.messages.verbose = arg == "on"
		r.detailLine(lineIDs{}, "Details are "+arg+".")
		return
	case "":
		arg = fmt.Sprintf("@%d", r.messages.last)
	}
	m, problem := r.messages.resolve(arg)
	if problem != "" {
		r.detailLine(lineIDs{}, problem)
		return
	}
	if m.timeline != "" {
		r.showDetails(m, true, false)
		return
	}
	if m.ids.context == (uuid.UUID{}) || r.disconnected || r.agents[m.ids.agent] == nil || r.owners[m.ids.context] != m.ids.agent {
		r.showDetails(m, true, m.ids.context != (uuid.UUID{}))
		return
	}
	// Copy at acceptance; neither a new selection nor ring eviction can
	// change which context this worker read addresses.
	r.pending = append(r.pending, job{ids: m.ids, details: &m})
}

func currentDetails(ctx context.Context, j *job) (message, error) {
	m := *j.details
	m.contextRevision = 0
	read := session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: m.ids.context, Operation: "context.status", Arguments: session.ContextStatus{}}
	result, err := j.session.Do(ctx, read)
	if err != nil {
		return m, err
	}
	v, ok := result.Data.(session.ContextView)
	if !ok || v.ContextID != m.ids.context {
		return m, ErrConfig
	}
	m.contextRevision = int64(v.Revision)
	for _, t := range v.Turns {
		if t.TurnID == m.ids.turn {
			m.turnRevision = t.OwnerVersion
		}
	}
	if m.ids.turn != (uuid.UUID{}) && m.turnRevision == 0 {
		read.CommandID, read.Operation, read.Arguments = uuid.NewV7(), "turn.status", session.TurnStatus{TurnID: m.ids.turn}
		result, err = j.session.Do(ctx, read)
		if err != nil {
			return m, err
		}
		t, ok := result.Data.(session.TurnView)
		if !ok || t.TurnID != m.ids.turn {
			return m, ErrConfig
		}
		m.turnRevision = t.OwnerVersion
	}
	return m, nil
}

func (r *runner) detailLine(ids lineIDs, text string) {
	if r.cfg.Format == Log {
		r.logLine(ids, "details", text)
		return
	}
	r.writeService("DwarfHarness: " + text + "\n")
}

func (r *runner) showDetails(m message, explicit, unknown bool) {
	last := ""
	if m.number == r.messages.last {
		last = ", the last message"
	}
	label := "recorded history"
	if m.timeline == "" {
		label = r.label(m.ids)
	}
	r.detailLine(m.ids, fmt.Sprintf("Details for @%d%s (%s):", m.number, last, label))
	fields := message{}
	fields.id("agent_id", m.ids.agent)
	fields.id("session_id", m.session)
	fields.id("context_id", m.ids.context)
	fields.id("selection_context_id", m.selection)
	fields.id("turn", m.ids.turn)
	fields.id("validation", m.validation)
	fields.id("failed_request", m.failedRequest)
	fields.extra += m.extra
	if m.output.Sequence > 0 {
		fields.extra += fmt.Sprintf(" source_sequence=%d artifact=%s", m.output.Sequence, m.output.Artifact)
	}
	fields.sequence("context_revision", uint64(m.contextRevision))
	fields.sequence("turn_revision", uint64(m.turnRevision))
	fields.sequence("record", m.record)
	if fields.extra != "" {
		r.detailLine(m.ids, strings.TrimSpace(fields.extra))
	}
	if unknown {
		r.detailLine(m.ids, "Current command numbers couldn't be read; they're unknown. Reconnect before sending a new command.")
	}
	if explicit {
		r.detailLine(m.ids, "new command_id for /send (not sent, not recorded): "+uuid.NewV7().String())
	}
}
