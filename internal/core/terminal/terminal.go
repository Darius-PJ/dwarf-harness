package terminal

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"unicode/utf8"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

// Agent is one registered agent's Session and the contexts the host enabled.
type Agent struct {
	AgentID   uuid.UUID
	SessionID uuid.UUID
	Session   session.Session
	Contexts  []Context
}

// Context is an enabled context and its public display title.
type Context struct {
	ContextID uuid.UUID
	Title     string
}

// Config wires Run to its owning host.
type Config struct {
	Agents []Agent
	Input  io.Reader
	Output io.Writer
	// Interactive marks console input. An end-of-input key read while the
	// selected context has an active turn pauses reading until that turn
	// ends, since a console interrupt can also end a pending read.
	Interactive bool
	Interrupts  <-chan os.Signal
	// Describe maps a Core error to fixed text without paths, values or
	// locators; nil prints only "refused".
	Describe func(error) string
	// Code returns a safe wire error token, or empty for a native error.
	Code func(error) string
	// Shutdown is the explicit host control. Leaving a view never calls it.
	Shutdown        func(context.Context, func(string)) error
	ConnectionDone  <-chan struct{}
	ConnectionError func() error
}

// ErrConfig refuses a Config without agents, I/O or with duplicate identities.
var ErrConfig = errors.New("terminal: invalid configuration")

type runner struct {
	cfg      Config
	ctx      context.Context
	notes    chan func()
	jobs     chan job
	pending  []job
	resume   chan struct{}
	wg       sync.WaitGroup
	agents   map[uuid.UUID]*Agent
	owners   map[uuid.UUID]uuid.UUID
	titles   map[uuid.UUID]string
	selected lineIDs
	turns    map[uuid.UUID]*turnState
	origins  map[uuid.UUID]lineIDs
	cursors  map[cursorKey]eventCursor
	paused   bool
	finals   int
	inflight int
	exit     bool
	forced   bool
	written  error
	notices  map[uuid.UUID]bool
	shutting bool
	joins    map[outageJoin]bool
}

type turnState struct {
	ids        lineIDs
	live       []byte
	shown      int
	liveDone   bool
	ended      bool
	outcome    string
	finalAsked bool
}

type cursorKey struct{ agent, session uuid.UUID }

type eventCursor struct {
	through uint64
	have    bool
}

type finalAnswer struct {
	state, text string
	finished    bool
}

type outageJoin struct {
	outage, agent uuid.UUID
	generation    int64
}

type outageListing struct {
	page    session.ServiceOutagePage
	changed bool
}

type job struct {
	session session.Session
	command session.Command
	ids     lineIDs
	notice  session.Event
	final   bool
}

type input struct {
	line     string
	eof      bool
	tooLarge bool
}

const liveLineBytes = 160

// Run serves line input and labelled output for the given Sessions until
// /quit, an interrupt at an idle prompt, end of input or ctx ends. It then
// detaches every view. Output is written by one goroutine in arrival order.
// Interactive mutations read their expectation before entering the worker queue.
func Run(ctx context.Context, cfg Config) error {
	r := &runner{cfg: cfg, notes: make(chan func()), jobs: make(chan job), resume: make(chan struct{}, 1), agents: map[uuid.UUID]*Agent{}, owners: map[uuid.UUID]uuid.UUID{}, titles: map[uuid.UUID]string{}, turns: map[uuid.UUID]*turnState{}}
	r.origins = make(map[uuid.UUID]lineIDs)
	r.cursors = make(map[cursorKey]eventCursor)
	valid := len(cfg.Agents) != 0 && cfg.Input != nil && cfg.Output != nil
	for i := range cfg.Agents {
		a := &cfg.Agents[i]
		if a.Session == nil || len(a.Contexts) == 0 || r.agents[a.AgentID] != nil {
			valid = false
			continue
		}
		r.agents[a.AgentID] = a
		for _, c := range a.Contexts {
			if _, dup := r.owners[c.ContextID]; dup {
				valid = false
			}
			r.owners[c.ContextID], r.titles[c.ContextID] = a.AgentID, c.Title
		}
	}
	if !valid {
		for _, a := range cfg.Agents {
			if a.Session != nil {
				a.Session.Close()
			}
		}
		return ErrConfig
	}
	inner, cancel := context.WithCancel(ctx)
	r.ctx = inner
	lines := make(chan input)
	go r.read(lines)
	r.wg.Add(1)
	go r.worker()
	for i := range cfg.Agents {
		r.start(&cfg.Agents[i])
	}
	first := cfg.Agents[0]
	r.selected = lineIDs{agent: first.AgentID, context: first.Contexts[0].ContextID}
	r.say(lineIDs{}, "ready", "selected "+r.selected.label()+" "+r.titles[r.selected.context]+"; commands: /context <agent> <context>, /status <turn>, /final <turn>, /cancel <turn>, /send <command JSON>, /shutdown, /quit")
	// Leaving first finishes the commands already read and the durable
	// answers already being fetched, so a script's last lines and an answer
	// that ended just before /quit are not dropped. Another interrupt leaves
	// at once.
	connectionDone := cfg.ConnectionDone
	for !r.exit || !r.forced && (r.finals > 0 || r.inflight > 0 || len(r.pending) > 0) {
		var send chan job
		var next job
		if len(r.pending) > 0 {
			send, next = r.jobs, r.pending[0]
		}
		input := lines
		if r.exit {
			input = nil
		}
		select {
		case <-connectionDone:
			connectionDone = nil
			var err error
			if cfg.ConnectionError != nil {
				err = cfg.ConnectionError()
			}
			if err != nil {
				cause := HostCauseFor("host_connection_lost")
				r.say(lineIDs{}, "host_connection_lost:", cause.Cause+"; next: "+cause.Next)
				r.written, r.exit, r.forced = err, true, true
			} else if !r.shutting {
				r.say(lineIDs{}, "host", "stopped")
				r.exit, r.forced = true, true
			}
		case <-inner.Done():
			r.exit, r.forced = true, true
		case f := <-r.notes:
			f()
		case send <- next:
			r.pending = r.pending[1:]
			r.inflight++
		case in := <-input:
			r.input(in)
		case <-cfg.Interrupts:
			if r.exit {
				r.forced = true
				r.say(lineIDs{}, "interrupt", "leaving without waiting for pending commands")
			} else {
				r.interrupt()
			}
		}
	}
	cancel()
	for _, a := range cfg.Agents {
		a.Session.Close()
	}
	r.wg.Wait()
	return r.written
}

// start takes one authorized snapshot, renders it, then starts the event
// stream at that snapshot's height. A failed snapshot has no head fallback.
func (r *runner) start(a *Agent) {
	snapshot, err := a.Session.Snapshot(r.ctx)
	if err != nil {
		r.snapshotFailed(a, err)
		return
	}
	r.snapshot(a, snapshot)
	r.wg.Add(1)
	go r.pump(a)
}

func (r *runner) snapshot(a *Agent, snapshot session.Snapshot) {
	for _, row := range snapshot.Contexts {
		ids := lineIDs{agent: row.AgentID, context: row.ContextID}
		r.say(ids, "context", row.Title)
		r.eligibilityView(ids, row.View.Eligibility)
		if row.View.Service != nil {
			r.writeService(renderServiceView(*row.View.Service) + renderServiceRecovery(row.View.Service.Recovery))
		}
		for _, turn := range row.View.Turns {
			turnIDs := lineIDs{agent: row.AgentID, context: row.ContextID, turn: turn.TurnID}
			r.turnView(turnIDs, turn)
			if turn.State != "recovery_pending" {
				r.track(turnIDs)
			}
		}
		if last := row.LastTurn; last != nil {
			turnIDs := lineIDs{agent: row.AgentID, context: row.ContextID, turn: last.TurnID}
			r.origins[last.TurnID] = turnIDs
			v := last.Result
			r.say(turnIDs, "last-result", fmt.Sprintf("turn=%s sequence=%d outcome=%s reason=%s model_calls=%d tool_dispatches=%d; next: /final %s", last.TurnID, last.Sequence, v.Outcome, v.Reason, v.ModelCalls, v.ToolDispatches, last.TurnID))
			if t := r.turns[last.TurnID]; t != nil {
				t.ended, t.outcome = true, v.Outcome
				r.settle(t)
			}
		}
		for _, validation := range row.Validations {
			r.writeService(renderValidationView(ids, validation))
		}
	}
	r.say(lineIDs{agent: a.AgentID}, "snapshot", fmt.Sprintf("through_seq=%d", snapshot.ThroughSequence))
	r.cursors[cursorKey{a.AgentID, a.SessionID}] = eventCursor{through: snapshot.ThroughSequence, have: true}
}

func (r *runner) snapshotFailed(a *Agent, err error) {
	if r.ctx.Err() != nil {
		return
	}
	code := ""
	if r.cfg.Code != nil {
		code = r.cfg.Code(err)
	}
	if code == "" {
		switch {
		case errors.Is(err, session.ErrClosed):
			code = "closed"
		case errors.Is(err, context.Canceled):
			code = "cancelled"
		case errors.Is(err, context.DeadlineExceeded):
			code = "deadline_exceeded"
		}
	}
	failure := "snapshot_failed"
	if code == "invalid_command" {
		failure = "recovery_unavailable"
	}
	if code == "" {
		code = r.describe(err)
	}
	cause := HostCauseFor(failure)
	r.say(lineIDs{agent: a.AgentID}, failure+":", cause.Cause+"; next: "+cause.Next+"; "+code)
}

// post hands f to the output goroutine; it fails once Run is stopping.
func (r *runner) post(f func()) bool {
	select {
	case r.notes <- f:
		return true
	case <-r.ctx.Done():
		return false
	}
}

func (r *runner) say(ids lineIDs, kind, text string) {
	label := "[terminal]"
	if ids.agent != (uuid.UUID{}) {
		label = ids.label()
	}
	if r.written != nil || r.cfg.Output == nil {
		return
	}
	if _, err := io.WriteString(r.cfg.Output, render(label, kind, text)); err != nil {
		r.written, r.exit, r.forced = err, true, true
	}
}

func (r *runner) writeService(text string) {
	if r.written != nil || r.cfg.Output == nil || text == "" {
		return
	}
	if _, err := io.WriteString(r.cfg.Output, text); err != nil {
		r.written, r.exit, r.forced = err, true, true
	}
}

func (r *runner) describe(err error) string {
	var refusal *RefusalError
	switch {
	case err == nil:
		return "unavailable"
	case errors.As(err, &refusal):
		return refusal.Error()
	case errors.Is(err, session.ErrEligibilityHeld):
		cause := HostCauseFor("held")
		return "eligibility held: " + cause.Cause + "; next: " + cause.Next
	case errors.Is(err, session.ErrClosed):
		cause := HostCauseFor("closed")
		return "closed: " + cause.Cause + "; next: " + cause.Next
	case errors.Is(err, session.ErrReattachRequired), errors.Is(err, session.ErrFinished):
		return err.Error()
	case errors.Is(err, context.Canceled):
		return "cancelled"
	}
	if r.cfg.Describe != nil {
		if text := r.cfg.Describe(err); text != "" {
			return text
		}
	}
	return "refused"
}

func (r *runner) read(lines chan<- input) {
	br := bufio.NewReaderSize(r.cfg.Input, 64<<10)
	for {
		line, err := readLine(br)
		var in input
		switch {
		case errors.Is(err, bufio.ErrTooLong):
			in.tooLarge = true
		case err != nil:
			if line != "" && !r.deliver(lines, input{line: line}) {
				return
			}
			if !r.deliver(lines, input{eof: true}) || !r.cfg.Interactive {
				return
			}
			select {
			case <-r.resume:
				continue
			case <-r.ctx.Done():
				return
			}
		default:
			in.line = line
		}
		if !r.deliver(lines, in) {
			return
		}
	}
}

func (r *runner) deliver(lines chan<- input, in input) bool {
	select {
	case lines <- in:
		return true
	case <-r.ctx.Done():
		return false
	}
}

// readLine returns one line without its line ending, discarding the rest of a
// line beyond MaxLineBytes and reporting bufio.ErrTooLong for it.
func readLine(br *bufio.Reader) (string, error) {
	var line []byte
	tooLong := false
	for {
		chunk, err := br.ReadSlice('\n')
		if !tooLong {
			line = append(line, chunk...)
			if len(line) > MaxLineBytes+2 {
				tooLong, line = true, nil
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if tooLong {
			return "", bufio.ErrTooLong
		}
		line = bytes.TrimSuffix(bytes.TrimSuffix(line, []byte("\n")), []byte("\r"))
		return string(line), err
	}
}

func (r *runner) input(in input) {
	switch {
	case in.tooLarge:
		r.say(lineIDs{}, "refused:", "input line exceeds 2 MiB")
	case in.eof && r.cfg.Interactive && r.activeSelected() != nil:
		r.paused = true
		r.say(lineIDs{}, "input", "ended while the selected turn is active; reading resumes when it ends (/quit leaves)")
	case in.eof:
		r.say(lineIDs{}, "input", "ended; detaching")
		r.exit = true
	default:
		r.line(in.line)
	}
}

func (r *runner) line(line string) {
	if line == "" {
		return
	}
	if !strings.HasPrefix(line, "/") {
		if !utf8.ValidString(line) {
			r.say(lineIDs{}, "refused:", "input is not valid UTF-8")
			return
		}
		ids := r.selected
		ids.turn = uuid.NewV7()
		r.prepare(ids, session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: ids.context, Operation: "message.send", Arguments: session.MessageSend{TurnID: ids.turn, Text: line, Artifacts: []ledger.ArtifactRef{}}})
		return
	}
	name, rest, _ := strings.Cut(line, " ")
	fields := strings.Fields(rest)
	switch name {
	case "/quit":
		r.exit = true
	case "/shutdown":
		if len(fields) != 0 || r.cfg.Shutdown == nil {
			cause := HostCauseFor("unavailable")
			r.say(lineIDs{}, "refused:", "host.shutdown unavailable: "+cause.Cause+"; next: "+cause.Next)
			return
		}
		r.shutting = true
		r.pending = append(r.pending, job{command: session.Command{Operation: "host.shutdown"}})
	case "/context":
		agent, okAgent := parseFieldID(fields, 0, 2)
		contextID, okContext := parseFieldID(fields, 1, 2)
		if !okAgent || !okContext || r.owners[contextID] != agent {
			r.say(lineIDs{}, "refused:", "/context needs an enabled agent UUID and one of its context UUIDs")
			return
		}
		r.selected = lineIDs{agent: agent, context: contextID}
		r.say(r.selected, "selected", r.titles[contextID])
	case "/status", "/cancel", "/final":
		turn, ok := parseFieldID(fields, 0, 1)
		if !ok {
			r.say(lineIDs{}, "refused:", name+" needs one turn UUID")
			return
		}
		ids := r.selected
		if origin, known := r.origins[turn]; known {
			ids = origin
		}
		ids.turn = turn
		if name == "/status" || name == "/final" {
			r.pending = append(r.pending, job{session: r.agents[ids.agent].Session, ids: ids, final: name == "/final", command: session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: ids.context, Operation: "turn.status", Arguments: session.TurnStatus{TurnID: turn}}})
		} else {
			r.prepare(ids, session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: ids.context, Operation: "turn.cancel", Arguments: session.TurnCancel{TurnID: turn}})
		}
	case "/service":
		q := session.ServiceStatus{}
		if len(fields) != 0 {
			id, ok := parseFieldID(fields, 0, 1)
			if !ok {
				r.say(lineIDs{}, "refused:", "/service needs at most one agent UUID")
				return
			}
			q.AgentID = id
		}
		r.queue(r.selected, session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: r.selected.context, Operation: "service.status", Arguments: q})
	case "/outages":
		if len(fields) != 0 {
			r.say(lineIDs{}, "refused:", "/outages takes no arguments")
			return
		}
		r.queue(r.selected, session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: r.selected.context, Operation: "service.outages", Arguments: session.ServiceOutages{}})
	case "/send":
		command, err := DecodeCommand([]byte(rest))
		if err != nil {
			r.say(lineIDs{}, "refused:", r.describe(err))
			return
		}
		agent, ok := r.owners[command.ContextID]
		if !ok {
			r.say(lineIDs{}, "refused:", "/send names a context that is not enabled")
			return
		}
		ids := lineIDs{agent: agent, context: command.ContextID}
		switch v := command.Arguments.(type) {
		case session.MessageSend:
			ids.turn = v.TurnID
		case session.TurnCancel:
			ids.turn = v.TurnID
		case session.TurnStatus:
			ids.turn = v.TurnID
		}
		r.queue(ids, command)
	default:
		r.say(lineIDs{}, "refused:", "unknown command; use /context, /status, /final, /cancel, /service, /outages, /send, /shutdown or /quit")
	}
}

func parseFieldID(fields []string, i, count int) (uuid.UUID, bool) {
	if len(fields) != count {
		return uuid.UUID{}, false
	}
	return parseID(fields[i])
}

// Shorthand reads the producer revision once, before queueing the immutable
// command. Explicit /send commands are never repaired or silently refreshed.
func (r *runner) prepare(ids lineIDs, command session.Command) {
	read := session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: ids.context, Operation: "context.status", Arguments: session.ContextStatus{}}
	if command.Operation == "turn.cancel" {
		read.Operation, read.Arguments = "turn.status", session.TurnStatus{TurnID: ids.turn}
	}
	result, err := r.agents[ids.agent].Session.Do(r.ctx, read)
	if err != nil {
		r.say(ids, "refused:", command.Operation+" "+r.describe(err))
		return
	}
	switch view := result.Data.(type) {
	case session.ContextView:
		command.Expected = &session.ExpectedEntity{Kind: "context", ID: ids.context, Revision: int64(view.Revision)}
	case session.TurnView:
		command.Expected = &session.ExpectedEntity{Kind: "continuation", ID: ids.turn, Revision: view.OwnerVersion}
	default:
		r.say(ids, "refused:", command.Operation+" "+r.describe(ErrConfig))
		return
	}
	r.queue(ids, command)
}

func (r *runner) queue(ids lineIDs, command session.Command) {
	r.pending = append(r.pending, job{session: r.agents[ids.agent].Session, command: command, ids: ids})
}

// worker runs Session commands one at a time in arrival order.
func (r *runner) worker() {
	defer r.wg.Done()
	for {
		select {
		case <-r.ctx.Done():
			return
		case j := <-r.jobs:
			var result session.CommandResult
			var err error
			if j.command.Operation == "host.shutdown" {
				err = r.cfg.Shutdown(r.ctx, func(state string) { r.post(func() { r.say(lineIDs{}, "host", state) }) })
			} else if _, ok := j.command.Arguments.(session.ServiceOutages); ok {
				result, err = collectServiceOutages(r.ctx, j.session, j.command)
			} else {
				result, err = j.session.Do(r.ctx, j.command)
			}
			if j.final && err == nil {
				view, ok := result.Data.(session.TurnView)
				if !ok {
					err = ErrConfig
				} else {
					answer := finalAnswer{state: view.State}
					if view.Result != nil && view.Result.Outcome == "finished" {
						answer.finished = true
						answer.text, err = j.session.FinalText(r.ctx, j.ids.turn)
					}
					result.Data = answer
				}
			}
			if !r.post(func() { r.result(j, result, err) }) {
				return
			}
		}
	}
}

// Three attempts bound a busy colony's stale-page restarts. Each failed
// attempt discards its prefix; the last one is printed as explicitly partial.
func collectServiceOutages(ctx context.Context, s session.Session, command session.Command) (session.CommandResult, error) {
	args := command.Arguments.(session.ServiceOutages)
	for attempt := 0; ; attempt++ {
		listing := outageListing{}
		for {
			command.Arguments = args
			result, err := s.Do(ctx, command)
			if errors.Is(err, session.ErrServicePageStale) {
				if attempt == 2 {
					listing.changed = true
					return session.CommandResult{CommandID: command.CommandID, Outcome: "ok", Data: listing}, nil
				}
				args.After, args.ThroughSequence = nil, 0
				break
			}
			if err != nil {
				return result, err
			}
			page, ok := result.Data.(session.ServiceOutagePage)
			if !ok {
				return result, ErrConfig
			}
			listing.page.ThroughSequence = page.ThroughSequence
			listing.page.Rows = append(listing.page.Rows, page.Rows...)
			if page.Next == nil {
				result.Data = listing
				return result, nil
			}
			args.After, args.ThroughSequence = page.Next, page.ThroughSequence
		}
	}
}

func (r *runner) result(j job, result session.CommandResult, err error) {
	r.inflight--
	operation := j.command.Operation
	if j.final {
		operation = "/final"
	}
	if operation == "host.shutdown" {
		r.shutting = false
		if err == nil {
			r.exit = true
			return
		}
	}
	if err != nil {
		r.say(j.ids, "refused:", operation+" "+r.describe(err))
		if view, ok := result.Data.(session.EligibilityView); ok {
			r.eligibilityView(j.ids, &view)
		}
		if view, ok := result.Data.(session.MutationView); ok && view.State != "" {
			text := fmt.Sprintf("id=%s state=%s binding_sequence=%d", view.RequestID, view.State, view.BindingSequence)
			if view.TurnID != (uuid.UUID{}) {
				text += " turn=" + view.TurnID.String()
			}
			if view.NativeReceiptSequence != 0 {
				text += fmt.Sprintf(" native_receipt_sequence=%d", view.NativeReceiptSequence)
			}
			if view.NativeEffectSequence != 0 {
				text += fmt.Sprintf(" native_effect_sequence=%d", view.NativeEffectSequence)
			}
			r.say(j.ids, "request", text)
		}
		return
	}
	switch v := result.Data.(type) {
	case finalAnswer:
		if v.finished {
			r.say(j.ids, "final (durable):", v.text)
		} else {
			r.say(j.ids, "final (durable)", "none: state="+v.state)
		}
	case session.ValidationView:
		r.writeService(renderValidationView(j.ids, v))
	case session.ServiceView:
		r.writeService(renderServiceView(v) + renderServiceRecovery(v.Recovery))
	case outageListing:
		switch notice := j.notice.Data.(type) {
		case ledger.RuntimeServiceOutageNotice:
			r.say(lineIDs{}, "event", fmt.Sprintf("%s notice=%s outage=%s", j.notice.Type, notice.NoticeID, notice.OutageID))
		case ledger.RuntimeServiceAgentChanged:
			r.say(lineIDs{}, "event", fmt.Sprintf("outage.updated outage=%s agent=%s generation=%d", notice.OutageID, notice.AgentID, notice.Generation))
		}
		r.writeService(renderServiceOutages(v.page.Rows, v.page.ThroughSequence))
		if v.changed {
			r.say(lineIDs{}, "outages", "list changed; partial results, run /outages again")
		} else if len(v.page.Rows) == 0 {
			r.say(lineIDs{}, "outages", "none")
		}
	case session.TurnView:
		r.turnView(j.ids, v)
	case session.ContextView:
		r.say(j.ids, "context", fmt.Sprintf("revision=%d turns=%d", v.Revision, len(v.Turns)))
		r.eligibilityView(j.ids, v.Eligibility)
		if v.Service != nil {
			r.writeService(renderServiceView(*v.Service) + renderServiceRecovery(v.Service.Recovery))
		}
		for _, turn := range v.Turns {
			r.turnView(lineIDs{agent: j.ids.agent, context: j.ids.context, turn: turn.TurnID}, turn)
		}
	default:
		text := operation + " " + result.Outcome
		if result.TurnID != (uuid.UUID{}) {
			text += " turn " + result.TurnID.String()
		}
		if result.ReceiptSequence != 0 {
			text += fmt.Sprintf(" receipt=%d effect=%d", result.ReceiptSequence, result.EffectSequence)
		}
		if operation == "turn.cancel" {
			switch result.Outcome {
			case "accepted":
				text += "; stop recorded, ending pending"
			case "too_late":
				text += "; native ending already committed"
			}
		}
		r.say(j.ids, "command", text)
	}
}

func (r *runner) turnView(ids lineIDs, v session.TurnView) {
	r.eligibilityView(ids, v.Eligibility)
	if v.State == "recovery_pending" {
		r.say(ids, "unresumable", fmt.Sprintf("recovery pending; saved_phase=%s wait_reason=%s owner_version=%d generation=%d; no resume is offered", v.SavedPhase, v.WaitReason, v.OwnerVersion, v.Generation))
		return
	}
	r.say(ids, "status", fmt.Sprintf("state=%s reason=%s model_calls=%d tool_dispatches=%d", v.State, v.Reason, v.ModelCalls, v.ToolDispatches))
	if v.OwnerVersion != 0 {
		r.say(ids, "owner", fmt.Sprintf("phase=%s wait_reason=%s version=%d generation=%d", v.SavedPhase, v.WaitReason, v.OwnerVersion, v.Generation))
	}
}

func (r *runner) eligibilityView(ids lineIDs, v *session.EligibilityView) {
	if v == nil {
		return
	}
	r.say(ids, "eligibility", fmt.Sprintf("state=%s reason=%s version=%d operation=%s through=%d", v.State, v.Reason, v.Version, v.OperationID, v.ThroughSequence))
	first := v.FirstAction
	if first == nil {
		return
	}
	text := "action=" + first.Declaration.ActionID.String()
	if first.Disposition != "" {
		text += fmt.Sprintf(" disposition=%s first_admitted_sequence=%d native_sequence=%d bound_sequence=%d native_ending_sequence=%d", first.Disposition, first.FirstAdmittedSequence, first.NativeSequence, first.BoundSequence, first.NativeEndingSequence)
	}
	r.say(ids, "first-action", text)
	r.eligibilityTurn(ids, "initial", first.Declaration.InitialTurn)
	r.eligibilityTurn(ids, "permitted", first.Declaration.PermittedTurn)
	if first.FirstAdmittedTurn != nil {
		r.eligibilityTurn(ids, "first-admitted", *first.FirstAdmittedTurn)
	}
	if refusal := first.Declaration.Refusal; first.Disposition == "admission_refused" && refusal != nil {
		r.say(ids, "first-action-refusal", fmt.Sprintf("stage=%s code=%s", refusal.Stage, refusal.Code))
	}
}

func (r *runner) eligibilityTurn(ids lineIDs, kind string, turn ledger.EligibilityTurn) {
	text := fmt.Sprintf("context=%s turn=%s start=%s admission=%s input_sha256=%s", turn.ContextID, turn.TurnID, turn.StartCommandID, turn.AdmissionCommandID, turn.InputSHA256)
	if task := turn.TaskBinding; task != nil {
		text += fmt.Sprintf(" task=%s assignment=%s generation=%d", task.TaskID, task.AssignmentID, task.Generation)
	}
	r.say(ids, "first-action-"+kind, text)
}

func (r *runner) activeSelected() *turnState {
	for _, t := range r.turns {
		if t.ids.context == r.selected.context && !t.ended {
			return t
		}
	}
	return nil
}

func (r *runner) interrupt() {
	if t := r.activeSelected(); t != nil {
		r.say(t.ids, "interrupt", "cancellation requested")
		r.prepare(t.ids, session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: t.ids.context, Operation: "turn.cancel", Arguments: session.TurnCancel{TurnID: t.ids.turn}})
		return
	}
	r.say(lineIDs{}, "interrupt", "idle prompt; detaching")
	r.exit = true
}

// cursor hands a position out only from the output goroutine. The pump never
// advances its own copy ahead of the displayed page.
func (r *runner) cursor(key cursorKey) (eventCursor, bool) {
	answer := make(chan eventCursor, 1)
	if !r.post(func() { answer <- r.cursors[key] }) {
		return eventCursor{}, false
	}
	select {
	case cursor := <-answer:
		return cursor, cursor.have
	case <-r.ctx.Done():
		return eventCursor{}, false
	}
}

// pump pages durable events and waits on Wake, never polling. Consecutive gaps
// without an applied page get only one recovery snapshot.
func (r *runner) pump(a *Agent) {
	defer r.wg.Done()
	key := cursorKey{a.AgentID, a.SessionID}
	recovered := false
	for {
		cursor, ok := r.cursor(key)
		if !ok {
			return
		}
		page, err := a.Session.Since(r.ctx, cursor.through, 128)
		if errors.Is(err, session.ErrCursorGap) {
			if !r.post(func() {
				r.cursors[key] = eventCursor{}
				cause := HostCauseFor("cursor_gap")
				r.say(lineIDs{agent: a.AgentID}, "cursor_gap:", cause.Cause+"; next: "+cause.Next)
			}) || recovered {
				return
			}
			snapshot, err := a.Session.Snapshot(r.ctx)
			if err != nil {
				r.post(func() { r.snapshotFailed(a, err) })
				return
			}
			if !r.post(func() { r.snapshot(a, snapshot) }) {
				return
			}
			recovered = true
			continue
		}
		if err != nil {
			if r.ctx.Err() == nil {
				r.post(func() { r.say(lineIDs{agent: a.AgentID}, "refused:", "event stream "+r.describe(err)) })
			}
			return
		}
		if !r.post(func() {
			for _, e := range page.Events {
				r.event(e)
			}
			r.cursors[key] = eventCursor{through: page.ThroughSequence, have: true}
		}) {
			return
		}
		recovered = false
		if page.ThroughSequence == cursor.through {
			select {
			case <-page.Wake:
			case <-r.ctx.Done():
				return
			}
		}
	}
}

func (r *runner) event(e session.Event) {
	ids := lineIDs{agent: e.AgentID, context: e.ContextID, turn: e.TurnID}
	switch v := e.Data.(type) {
	case session.ValidationView:
		r.writeService(renderValidationView(ids, v))
	case session.ValidationHookRefusal:
		r.say(ids, "validation", fmt.Sprintf("hook=%s refused reason=%s; review the hook's check definition and validation settings", v.HookID, v.Reason))
	case ledger.RuntimeServiceAgentChanged:
		if e.Type == "service.changed" {
			a := r.agents[v.AgentID]
			ids := lineIDs{agent: a.AgentID, context: a.Contexts[0].ContextID}
			r.queue(ids, session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: ids.context, Operation: "service.status", Arguments: session.ServiceStatus{}})
			return
		}
		key := outageJoin{v.OutageID, v.AgentID, v.Generation}
		if r.joins == nil {
			r.joins = make(map[outageJoin]bool)
		}
		if r.joins[key] {
			return
		}
		r.joins[key] = true
		r.queueOutage(e, v.OutageID)
	case ledger.RuntimeServiceOutageNotice:
		if r.notices == nil {
			r.notices = make(map[uuid.UUID]bool)
		}
		if r.notices[v.NoticeID] {
			return
		}
		r.notices[v.NoticeID] = true
		r.queueOutage(e, v.OutageID)
	case session.EligibilityView:
		r.say(ids, "event", e.Type)
		r.eligibilityView(ids, &v)
	case ledger.RuntimeTurnBound:
		r.track(ids)
		r.say(ids, "event", e.Type+" "+e.TurnID.String())
	case ledger.RuntimeToolStarted:
		r.say(ids, "event", e.Type+" "+v.ToolName+" "+v.Operation)
	case ledger.RuntimeToolResult:
		r.say(ids, "event", e.Type+" "+v.Outcome)
	case ledger.ObjectRef:
		r.say(ids, "event", fmt.Sprintf("%s %d bytes", e.Type, v.Bytes))
	case ledger.RuntimePaidResult:
		text := e.Type + " " + v.Kind
		if v.CostMicros != nil {
			text += fmt.Sprintf(" cost_micros=%d", *v.CostMicros)
		}
		r.say(ids, "event", text)
	case ledger.RuntimeTurnResult:
		r.say(ids, "event", fmt.Sprintf("%s outcome=%s reason=%s model_calls=%d tool_dispatches=%d", e.Type, v.Outcome, v.Reason, v.ModelCalls, v.ToolDispatches))
		r.origins[ids.turn] = ids
		t := r.turns[ids.turn]
		if t == nil {
			t = &turnState{ids: ids, liveDone: true}
			r.turns[ids.turn] = t
		}
		t.ended, t.outcome = true, v.Outcome
		r.settle(t)
	default:
		r.say(ids, "event", e.Type)
	}
}

func (r *runner) queueOutage(event session.Event, outage uuid.UUID) {
	a := r.cfg.Agents[0]
	ids := lineIDs{agent: a.AgentID, context: a.Contexts[0].ContextID}
	r.pending = append(r.pending, job{session: a.Session, ids: ids, notice: event, command: session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: ids.context, Operation: "service.outages", Arguments: session.ServiceOutages{OutageID: outage}}})
}

// track attaches live text once per turn; the turn keeps its bound IDs.
func (r *runner) track(ids lineIDs) {
	r.origins[ids.turn] = ids
	if r.turns[ids.turn] != nil {
		return
	}
	r.turns[ids.turn] = &turnState{ids: ids}
	r.wg.Add(1)
	go r.live(r.agents[ids.agent].Session, ids)
}

// live forwards provisional text. A slow view reattaches and prints only the
// suffix beyond the bytes it already displayed.
func (r *runner) live(s session.Session, ids lineIDs) {
	defer r.wg.Done()
	for {
		snapshot, sub, err := s.LiveText(r.ctx, ids.turn)
		if err != nil {
			r.post(func() { r.liveDone(ids, err) })
			return
		}
		if !r.post(func() { r.liveSnapshot(ids, snapshot.Text, sub != nil) }) {
			if sub != nil {
				sub.Close()
			}
			return
		}
		if sub == nil {
			r.post(func() { r.liveDone(ids, nil) })
			return
		}
		for delta := range sub.Deltas {
			text := delta.Text
			if !r.post(func() { r.liveText(ids, text) }) {
				sub.Close()
				return
			}
		}
		err = sub.Err()
		sub.Close()
		if !errors.Is(err, session.ErrReattachRequired) {
			r.post(func() { r.liveDone(ids, err) })
			return
		}
	}
}

func (r *runner) liveSnapshot(ids lineIDs, text string, subscribed bool) {
	t := r.turns[ids.turn]
	if t == nil {
		return
	}
	if len(text) < t.shown {
		if !subscribed {
			return
		}
		cause := HostCauseFor("live_reset")
		r.say(ids, "live_reset:", cause.Cause+"; next: "+cause.Next)
		t.live, t.shown = nil, 0
	}
	r.liveText(ids, text[t.shown:])
}

func (r *runner) liveText(ids lineIDs, text string) {
	t := r.turns[ids.turn]
	if t == nil {
		return
	}
	t.shown += len(text)
	t.live = append(t.live, text...)
	for {
		end := bytes.IndexByte(t.live, '\n')
		if end < 0 && len(t.live) > liveLineBytes {
			// A long unbroken line is shown in rune-aligned pieces.
			end = liveLineBytes
			for end > 0 && !utf8.RuneStart(t.live[end]) {
				end--
			}
		}
		if end < 0 {
			return
		}
		r.say(ids, "live (provisional):", string(t.live[:end]))
		if end < len(t.live) && t.live[end] == '\n' {
			end++
		}
		t.live = t.live[end:]
	}
}

func (r *runner) liveDone(ids lineIDs, err error) {
	t := r.turns[ids.turn]
	if t == nil {
		return
	}
	if len(t.live) > 0 {
		r.say(ids, "live (provisional):", string(t.live))
		t.live = nil
	}
	if err != nil && !errors.Is(err, session.ErrFinished) && !errors.Is(err, session.ErrClosed) {
		r.say(ids, "live (provisional)", "stopped: "+r.describe(err))
	}
	t.liveDone = true
	r.settle(t)
}

// settle prints the durable answer only after both the recorded ending and
// the end of provisional text, so the two never interleave for one turn.
func (r *runner) settle(t *turnState) {
	if !t.ended || !t.liveDone || t.finalAsked {
		return
	}
	t.finalAsked = true
	if t.outcome != "finished" {
		r.say(t.ids, "final (durable)", "none: the turn ended "+t.outcome)
		delete(r.turns, t.ids.turn)
		r.resumeInput()
		return
	}
	ids, s := t.ids, r.agents[t.ids.agent].Session
	r.finals++
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		text, err := s.FinalText(r.ctx, ids.turn)
		r.post(func() {
			if err != nil {
				r.say(ids, "final (durable)", "unavailable: "+r.describe(err))
			} else {
				r.say(ids, "final (durable):", text)
			}
			delete(r.turns, ids.turn)
			r.finals--
			r.resumeInput()
		})
	}()
}

// resumeInput restarts paused interactive input once the selected context
// has no active turn and that turn's answer is displayed.
func (r *runner) resumeInput() {
	if r.paused && r.activeSelected() == nil {
		r.paused = false
		select {
		case r.resume <- struct{}{}:
		default:
		}
	}
}
