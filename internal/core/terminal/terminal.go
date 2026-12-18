package terminal

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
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

// Connection owns all views on one host transport. Run closes it on replacement,
// loss or exit; closing a view alone never closes a shared transport.
type Connection struct {
	Inspector Inspector
	HostID    uuid.UUID
	Agents    []Agent
	Done      <-chan struct{}
	Err       func() error
	Shutdown  func(context.Context, func(string)) error
	Close     func()
	// Code returns a safe wire error token, or empty for a native error.
	Code func(error) string
	// HostLines is the executable's rendered host state and startup summary.
	HostLines string
}

// Config wires Run to its owning host.
type Config struct {
	Connection Connection
	// ColonyRoot is view-local and is used only to exclude export destinations.
	// An absent root disables file exports, never the other owner reads.
	ColonyRoot string
	Reconnect  func(context.Context) (Connection, error)
	Input      io.Reader
	Output     io.Writer
	// Interactive marks console input. An end-of-input key read while the
	// selected context has an active turn pauses reading until that turn
	// ends, since a console interrupt can also end a pending read.
	Interactive bool
	Interrupts  <-chan os.Signal
	// Describe maps a Core error to fixed text without paths, values or
	// locators; nil prints only "refused".
	Describe func(error) string
}

// ErrConfig refuses missing I/O, duplicate identities, or a connection without
// either enabled agents or an owner inspector.
var ErrConfig = errors.New("terminal: invalid configuration")

type runner struct {
	cfg                  Config
	ctx                  context.Context
	notes                chan posted
	jobs                 chan *job
	pending              []job
	resume               chan struct{}
	wg                   sync.WaitGroup
	agents               map[uuid.UUID]*Agent
	owners               map[uuid.UUID]uuid.UUID
	titles               map[uuid.UUID]string
	selected             lineIDs
	turns                map[uuid.UUID]*turnState
	origins              map[uuid.UUID]lineIDs
	finalPrinted         map[uuid.UUID]bool // Retained across reconnects, released when Run ends.
	cursors              map[cursorKey]eventCursor
	promotions           map[uuid.UUID]*promotionTracking
	paused               bool
	finals               int
	inflight             int
	exit                 bool
	forced               bool
	written              error
	notices              map[uuid.UUID]bool
	shutting             bool
	joins                map[outageJoin]bool
	connection           *connectionState
	epoch                uint64
	connectionDone       <-chan struct{}
	disconnected         bool
	connectionError      error
	running              *job
	inspectionQuery      uuid.UUID // owned by the serial command worker
	inspectionConnection *connectionState
	inspectionDiagnostic bool
	lastOutput           *launcher.InspectOutput
	lastRefusal          *launcher.TimelineRow
}

type connectionState struct {
	Connection
	ctx    context.Context
	cancel context.CancelFunc
	epoch  uint64
	closed bool
}

type posted struct {
	epoch uint64
	apply func()
}

type snapshotAnswer struct {
	snapshot session.Snapshot
	err      error
}

type reconnectAnswer struct {
	connection Connection
	snapshots  map[cursorKey]snapshotAnswer
}

type turnState struct {
	ids        lineIDs
	live       []byte
	shown      int
	liveDone   bool
	ended      bool
	outcome    string
	finalAsked bool
	host       uuid.UUID
	liveEpoch  uint64
}

type promotionTracking struct {
	session uuid.UUID
	shown   map[uuid.UUID]promotionShown
	stopped bool
}

type promotionShown struct {
	view    session.PromotionView
	missing bool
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
	inspection       *inspectionCommand
	session          session.Session
	command          session.Command
	ids              lineIDs
	notice           session.Event
	final            bool
	connection       *connectionState
	reconnect        bool
	cursors          map[cursorKey]eventCursor
	sweep            bool
	promotionSweep   bool
	promotionChanged bool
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
	r := &runner{cfg: cfg, notes: make(chan posted), jobs: make(chan *job), resume: make(chan struct{}, 1), turns: map[uuid.UUID]*turnState{}, origins: map[uuid.UUID]lineIDs{}, cursors: map[cursorKey]eventCursor{}}
	if cfg.Input == nil || cfg.Output == nil || !r.bind(cfg.Connection) {
		closeConnection(cfg.Connection)
		return ErrConfig
	}
	inner, cancel := context.WithCancel(ctx)
	r.ctx = inner
	r.install(cfg.Connection)
	lines := make(chan input)
	go r.read(lines)
	r.wg.Add(1)
	go r.worker()
	r.writeService(cfg.Connection.HostLines)
	for i := range cfg.Connection.Agents {
		r.start(&cfg.Connection.Agents[i])
	}
	if len(cfg.Connection.Agents) != 0 {
		first := cfg.Connection.Agents[0]
		r.selected = lineIDs{agent: first.AgentID, context: first.Contexts[0].ContextID}
	}
	r.say(lineIDs{}, "ready", "selected "+r.selected.label()+" "+r.titles[r.selected.context]+"; commands: /context <agent> <context>, /status <turn>, /final <turn>, /cancel <turn>, /send <command JSON>, /timeline, /output, /cause, /spend, /tasks, /storage, /export, /more, /diagnostic, /help inspect, /reconnect, /shutdown, /quit")
	// Finish already-read commands and final answers unless another interrupt
	// forces detachment. Connection loss retires their epoch without waiting.
	for !r.exit || !r.forced && (r.finals > 0 || r.inflight > 0 || len(r.pending) > 0) {
		var send chan *job
		var next *job
		if len(r.pending) > 0 && r.running == nil {
			j := r.pending[0]
			if !j.reconnect && j.inspection == nil && j.command.Operation != "host.shutdown" && !r.enabled(j.ids) {
				r.pending = r.pending[1:]
				continue
			}
			j.connection = r.connection
			if j.reconnect {
				j.cursors = make(map[cursorKey]eventCursor, len(r.cursors))
				for key, cursor := range r.cursors {
					j.cursors[key] = cursor
				}
			} else if a := r.agents[j.ids.agent]; a != nil {
				j.session = a.Session
			}
			send, next = r.jobs, &j
		}
		input := lines
		if r.exit {
			input = nil
		}
		select {
		case <-r.connectionDone:
			r.connectionDone = nil
			var err error
			if r.connection.Err != nil {
				err = r.connection.Err()
			}
			if err != nil {
				r.lost(err)
			} else if !r.shutting {
				r.say(lineIDs{}, "host", "stopped")
				r.exit, r.forced = true, true
			}
		case <-inner.Done():
			r.exit, r.forced = true, true
		case note := <-r.notes:
			// A reader's failure can arrive before Done wins the select. Retire
			// its epoch first, rather than printing a second loss through it.
			if !r.disconnected && r.connection.Err != nil {
				if err := r.connection.Err(); err != nil {
					r.lost(err)
				}
			}
			if note.epoch == 0 || note.epoch == r.epoch {
				note.apply()
			}
		case send <- next:
			r.pending = r.pending[1:]
			r.running = next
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
	r.leave()
	r.wg.Wait()
	r.finalPrinted = nil
	if r.written != nil {
		return r.written
	}
	return r.connectionError
}

func (r *runner) bind(connection Connection) bool {
	agents := make(map[uuid.UUID]*Agent)
	owners := make(map[uuid.UUID]uuid.UUID)
	titles := make(map[uuid.UUID]string)
	for i := range connection.Agents {
		a := &connection.Agents[i]
		if a.Session == nil || len(a.Contexts) == 0 || agents[a.AgentID] != nil {
			return false
		}
		agents[a.AgentID] = a
		for _, c := range a.Contexts {
			if _, dup := owners[c.ContextID]; dup {
				return false
			}
			owners[c.ContextID], titles[c.ContextID] = a.AgentID, c.Title
		}
	}
	if len(agents) == 0 && connection.Inspector == nil {
		return false
	}
	r.agents, r.owners, r.titles = agents, owners, titles
	return true
}

func closeConnection(connection Connection) {
	for _, a := range connection.Agents {
		if a.Session != nil {
			a.Session.Close()
		}
	}
	if connection.Close != nil {
		connection.Close()
	}
}

func (r *runner) install(connection Connection) {
	r.epoch++
	ctx, cancel := context.WithCancel(r.ctx)
	r.connection = &connectionState{Connection: connection, ctx: ctx, cancel: cancel, epoch: r.epoch}
	r.connectionDone = connection.Done
	r.disconnected, r.connectionError = false, nil
}

func (r *runner) leave() {
	if r.connection == nil || r.connection.closed {
		return
	}
	r.connection.closed = true
	r.connection.cancel()
	closeConnection(r.connection.Connection)
	r.connectionDone = nil
}

func (r *runner) cause(ids lineIDs, code, prefix string) {
	cause := HostCauseFor(code)
	r.lastRefusal = &launcher.TimelineRow{Kind: "cause", AgentID: ids.agent, ContextID: ids.context, TurnID: ids.turn, Cause: &launcher.InspectionCause{Class: "refused", Code: code, Evidence: "live"}}
	r.say(ids, code+":", prefix+cause.Cause+"; next: "+cause.Next)
}

func (r *runner) unsent(j job, code string) {
	operation := j.command.Operation
	if j.final {
		operation = "/final"
	} else if j.reconnect {
		operation = "/reconnect"
	}
	text := fmt.Sprintf("%s id=%s turn=%s ", operation, j.command.CommandID, j.ids.turn)
	if expected := j.command.Expected; expected != nil {
		text += fmt.Sprintf("expected.kind=%s expected.id=%s expected.revision=%d ", expected.Kind, expected.ID, expected.Revision)
	}
	r.cause(j.ids, code, text)
}

func (j job) mutation() bool {
	if j.final || j.reconnect || j.inspection != nil {
		return false
	}
	switch j.command.Operation {
	case "turn.status", "context.status", "service.status", "service.outages", "validation.status", "promotion.status":
		return false
	default:
		return true
	}
}

func (r *runner) lost(err error) {
	if r.disconnected {
		return
	}
	r.cause(lineIDs{}, "host_connection_lost", "")
	for _, j := range r.pending {
		r.unsent(j, "not_sent")
	}
	r.pending = nil
	if j := r.running; j != nil && !j.reconnect {
		if j.mutation() {
			r.unsent(*j, "outcome_unknown")
		} else {
			r.say(j.ids, "refused:", j.command.Operation+" "+r.describe(err))
		}
		r.running, r.inflight = nil, 0
	}
	r.disconnected, r.connectionError = true, err
	r.epoch++
	r.leave()
	r.shutting = false
	r.finals = 0
	for _, t := range r.turns {
		if len(t.live) > 0 {
			r.say(t.ids, "live (provisional):", string(t.live))
			t.live = nil
		}
		t.liveDone, t.finalAsked = true, false
	}
	if r.paused {
		r.paused, r.exit = false, true
	}
}

// start takes one authorized snapshot, renders it, then starts the event
// stream at that snapshot's height. A failed snapshot has no head fallback.
func (r *runner) start(a *Agent) {
	snapshot, err := a.Session.Snapshot(r.connection.ctx)
	if err != nil {
		r.snapshotFailed(a, err)
		return
	}
	r.snapshot(a, snapshot)
	r.wg.Add(1)
	go r.pump(r.connection, a)
}

func (r *runner) snapshot(a *Agent, snapshot session.Snapshot) {
	listed := make(map[uuid.UUID]bool)
	for _, row := range snapshot.Contexts {
		ids := lineIDs{agent: row.AgentID, context: row.ContextID}
		r.say(ids, "context", row.Title)
		r.eligibilityView(ids, row.View.Eligibility)
		if row.View.Service != nil {
			r.writeService(renderServiceView(*row.View.Service) + renderServiceRecovery(row.View.Service.Recovery))
		}
		for _, turn := range row.View.Turns {
			listed[turn.TurnID] = true
			turnIDs := lineIDs{agent: row.AgentID, context: row.ContextID, turn: turn.TurnID}
			r.turnView(turnIDs, turn)
			r.origins[turn.TurnID] = turnIDs
			if turn.State == "recovery_pending" {
				delete(r.turns, turn.TurnID)
				r.resumeInput()
			} else {
				r.track(turnIDs)
				if t := r.turns[turn.TurnID]; t != nil && turn.Result != nil {
					t.ended, t.outcome = true, turn.Result.Outcome
					r.settle(t)
				}
			}
		}
		if last := row.LastTurn; last != nil {
			listed[last.TurnID] = true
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
	r.attachPromotions(a)
	for turn, t := range r.turns {
		if t.ids.agent == a.AgentID && !t.ended && !listed[turn] {
			r.queueStatus(t.ids)
		}
	}
}

func (r *runner) snapshotFailed(a *Agent, err error) {
	if r.ctx.Err() != nil {
		return
	}
	code := r.code(err)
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

// post hands work to the output goroutine until its connection is cancelled.
// Worker completions use the Run context so a retired epoch cannot strand it.
func (r *runner) post(connection *connectionState, f func()) bool {
	ctx, epoch := r.ctx, uint64(0)
	if connection != nil {
		ctx, epoch = connection.ctx, connection.epoch
	}
	select {
	case r.notes <- posted{epoch: epoch, apply: f}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (r *runner) code(err error) string {
	if r.connection != nil && r.connection.Code != nil {
		return r.connection.Code(err)
	}
	return ""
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
	var typed interface {
		OwnerRefusal() (launcher.Code, launcher.RefusalDetail, string)
	}
	if errors.As(err, &typed) {
		code, detail, state := typed.OwnerRefusal()
		if detail.Reason != "" {
			row := launcher.TimelineRow{Kind: "cause", Cause: &launcher.InspectionCause{Class: detail.Class, Code: detail.Reason, Evidence: "live", ScopeKind: detail.ScopeKind, ScopeID: detail.ScopeID, RouteID: detail.RouteID, CredentialScopeID: detail.CredentialScopeID, Operation: detail.Operation}}
			r.lastRefusal = &row
			text := string(code) + "; " + strings.TrimSpace(renderInspectionCause(row, string(code)))
			if detail.Name != "" {
				text += " name=" + detail.Name
			}
			if state != "" {
				text += " state=" + state
			}
			return text
		}
	}
	switch code := r.code(err); code {
	case "host_connection_lost", "protocol_error", "incompatible":
		cause := HostCauseFor(code)
		return code + ": " + cause.Cause + "; next: " + cause.Next
	}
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
	case in.eof && !r.disconnected && r.cfg.Interactive && r.activeSelected() != nil:
		r.paused = true
		r.say(lineIDs{}, "input", "ended while the selected turn is active; reading resumes when it ends (/quit leaves)")
	case in.eof:
		r.say(lineIDs{}, "input", "ended; detaching")
		r.exit = true
		r.forced = r.disconnected
	default:
		r.line(in.line)
	}
}

func (r *runner) line(line string) {
	if line == "" {
		return
	}
	name, rest, _ := strings.Cut(line, " ")
	if r.disconnected && name != "/reconnect" && name != "/context" && name != "/quit" {
		r.cause(lineIDs{}, "disconnected", "")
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
	fields := strings.Fields(rest)
	switch name {
	case "/timeline", "/output", "/cause", "/spend", "/tasks", "/storage", "/export", "/more", "/diagnostic":
		r.inspectionLine(name, rest)
	case "/help":
		if strings.TrimSpace(rest) == "inspect" || strings.TrimSpace(rest) == "" {
			r.inspectHelp()
		} else {
			r.cause(lineIDs{}, "inspection_invalid_selection", "")
		}
	case "/quit":
		r.exit = true
		r.forced = r.disconnected
	case "/reconnect":
		if len(fields) != 0 || r.cfg.Reconnect == nil {
			r.cause(lineIDs{}, "unavailable", "/reconnect ")
			return
		}
		r.pending = append(r.pending, job{reconnect: true})
	case "/shutdown":
		if len(fields) != 0 || r.connection.Shutdown == nil {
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
		if !r.enabled(ids) {
			return
		}
		if name == "/status" || name == "/final" {
			r.pending = append(r.pending, job{ids: ids, final: name == "/final", command: session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: ids.context, Operation: "turn.status", Arguments: session.TurnStatus{TurnID: turn}}})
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
		r.say(lineIDs{}, "refused:", "unknown command; use /context, /status, /final, /cancel, /service, /outages, /send, /timeline, /output, /cause, /spend, /tasks, /storage, /export, /more, /diagnostic, /help inspect, /reconnect, /shutdown or /quit")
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
	if !r.enabled(ids) {
		return
	}
	read := session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: ids.context, Operation: "context.status", Arguments: session.ContextStatus{}}
	if command.Operation == "turn.cancel" {
		read.Operation, read.Arguments = "turn.status", session.TurnStatus{TurnID: ids.turn}
	}
	result, err := r.agents[ids.agent].Session.Do(r.connection.ctx, read)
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
	if r.enabled(ids) {
		if strings.HasPrefix(command.Operation, "promotion.") {
			r.promotionTracking(ids).stopped = false
		}
		r.pending = append(r.pending, job{command: command, ids: ids})
	}
}

func (r *runner) enabled(ids lineIDs) bool {
	if r.agents[ids.agent] == nil || r.owners[ids.context] != ids.agent {
		r.cause(ids, "selection_unavailable", "")
		return false
	}
	return true
}

func (r *runner) queueStatus(ids lineIDs) {
	for _, j := range r.pending {
		if j.sweep && j.ids == ids {
			return
		}
	}
	if r.agents[ids.agent] != nil && r.owners[ids.context] == ids.agent {
		r.pending = append(r.pending, job{ids: ids, sweep: true, command: session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: ids.context, Operation: "turn.status", Arguments: session.TurnStatus{TurnID: ids.turn}}})
	}
}

func (r *runner) promotionTracking(ids lineIDs) *promotionTracking {
	if r.promotions == nil {
		r.promotions = make(map[uuid.UUID]*promotionTracking)
	}
	state := r.promotions[ids.context]
	sessionID := r.agents[ids.agent].SessionID
	if state == nil || state.session != sessionID {
		state = &promotionTracking{session: sessionID, shown: make(map[uuid.UUID]promotionShown)}
		r.promotions[ids.context] = state
	}
	return state
}

func (r *runner) attachPromotions(a *Agent) {
	for _, c := range a.Contexts {
		ids := lineIDs{agent: a.AgentID, context: c.ContextID}
		r.promotionTracking(ids).stopped = false
		r.queuePromotionStatus(ids, uuid.UUID{}, false)
	}
}

func promotionLive(v session.PromotionView) bool {
	return v.State == "pending" || v.State == "finalizing" || v.CheckStopping
}

func (r *runner) wakePromotions(a *Agent) {
	for _, c := range a.Contexts {
		ids := lineIDs{agent: a.AgentID, context: c.ContextID}
		state := r.promotionTracking(ids)
		if state.stopped {
			continue
		}
		for _, shown := range state.shown {
			if promotionLive(shown.view) {
				r.queuePromotionStatus(ids, uuid.UUID{}, true)
				break
			}
		}
	}
}

// Only pending reads are deduplicated: a wake during an in-flight read owes
// one further read, otherwise a completion just past that read could be lost.
func (r *runner) queuePromotionStatus(ids lineIDs, request uuid.UUID, changed bool) {
	if r.agents[ids.agent] == nil || r.owners[ids.context] != ids.agent || r.promotionTracking(ids).stopped {
		return
	}
	for i := range r.pending {
		j := &r.pending[i]
		if j.promotionSweep && j.ids == ids && j.command.Arguments.(session.PromotionStatus).RequestID == request {
			j.promotionChanged = j.promotionChanged && changed
			return
		}
	}
	r.pending = append(r.pending, job{ids: ids, promotionSweep: true, promotionChanged: changed, command: session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: ids.context, Operation: "promotion.status", Arguments: session.PromotionStatus{RequestID: request}}})
}

func (r *runner) showPromotion(ids lineIDs, v session.PromotionView, changed bool) {
	state := r.promotionTracking(ids)
	previous, found := state.shown[v.RequestID]
	old := previous.view
	if !changed || !found || old.State != v.State || old.Phase != v.Phase || old.Reason != v.Reason || old.Visibility != v.Visibility || old.CheckStopping != v.CheckStopping {
		r.writeService(renderPromotionView(ids, v))
	}
	previous.view = v
	state.shown[v.RequestID] = previous
}

func (r *runner) promotionStatus(j job, views []session.PromotionView) {
	state := r.promotionTracking(j.ids)
	listed := make(map[uuid.UUID]bool)
	for _, v := range views {
		listed[v.RequestID] = true
		if j.command.Arguments.(session.PromotionStatus).RequestID == (uuid.UUID{}) {
			shown := state.shown[v.RequestID]
			shown.missing = false
			state.shown[v.RequestID] = shown
		}
		r.showPromotion(j.ids, v, j.promotionChanged)
	}
	if j.command.Arguments.(session.PromotionStatus).RequestID == (uuid.UUID{}) {
		for id, shown := range state.shown {
			if !listed[id] && promotionLive(shown.view) && !shown.missing {
				shown.missing = true
				state.shown[id] = shown
				r.queuePromotionStatus(j.ids, id, false)
			}
		}
	}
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
			ctx := j.connection.ctx
			if j.reconnect {
				answer := reconnectAnswer{}
				answer.connection, err = r.cfg.Reconnect(r.ctx)
				if err == nil {
					answer.snapshots = make(map[cursorKey]snapshotAnswer)
					for _, a := range answer.connection.Agents {
						key := cursorKey{a.AgentID, a.SessionID}
						if !j.cursors[key].have {
							snapshot, failure := a.Session.Snapshot(r.ctx)
							answer.snapshots[key] = snapshotAnswer{snapshot, failure}
						}
					}
				}
				result.Data = answer
			} else if j.inspection != nil {
				result.Data, err = r.inspect(j)
			} else if j.command.Operation == "host.shutdown" {
				err = j.connection.Shutdown(ctx, func(state string) { r.post(j.connection, func() { r.say(lineIDs{}, "host", state) }) })
			} else if j.session == nil {
				err = ErrConfig
			} else if _, ok := j.command.Arguments.(session.ServiceOutages); ok {
				result, err = collectServiceOutages(ctx, j.session, j.command)
			} else {
				result, err = j.session.Do(ctx, j.command)
			}
			if j.final && err == nil {
				view, ok := result.Data.(session.TurnView)
				if !ok {
					err = ErrConfig
				} else {
					answer := finalAnswer{state: view.State}
					if view.Result != nil && view.Result.Outcome == "finished" {
						answer.finished = true
						answer.text, err = j.session.FinalText(ctx, j.ids.turn)
					}
					result.Data = answer
				}
			}
			completion := j.connection
			if j.reconnect {
				// A reconnect can complete after its old connection was lost.
				completion = nil
			}
			if !r.post(completion, func() {
				if r.running != j {
					return
				}
				r.running = nil
				r.result(*j, result, err)
			}) {
				if answer, ok := result.Data.(reconnectAnswer); ok {
					closeConnection(answer.connection)
				}
				if r.ctx.Err() != nil {
					return
				}
			}
		}
	}
}

func (r *runner) reconnected(answer reconnectAnswer, err error) {
	if err == nil && !r.bind(answer.connection) {
		closeConnection(answer.connection)
		err = ErrConfig
	}
	if err != nil {
		code := r.code(err)
		if code == "" {
			code = "unavailable"
		}
		r.cause(lineIDs{}, code, "/reconnect ")
		return
	}
	oldHost := r.connection.HostID
	r.leave()
	r.finals = 0
	r.install(answer.connection)
	r.say(lineIDs{}, "host", answer.connection.HostID.String()+" reconnected")
	if oldHost != answer.connection.HostID {
		r.writeService(answer.connection.HostLines)
	}
	if r.agents[r.selected.agent] == nil || r.owners[r.selected.context] != r.selected.agent {
		r.selected = lineIDs{}
		r.cause(lineIDs{}, "selection_unavailable", "")
	}
	for turn, t := range r.turns {
		if t.host != answer.connection.HostID {
			if t.shown != 0 {
				r.cause(t.ids, "live_stream_lost", "")
			}
			t.live, t.shown = nil, 0
		} else if len(t.live) > 0 {
			r.say(t.ids, "live (provisional):", string(t.live))
			t.live = nil
		}
		t.liveDone, t.finalAsked = true, false
		if r.agents[t.ids.agent] == nil || r.owners[t.ids.context] != t.ids.agent {
			delete(r.turns, turn)
		}
	}
	for i := range answer.connection.Agents {
		a := &answer.connection.Agents[i]
		key := cursorKey{a.AgentID, a.SessionID}
		if cursor := r.cursors[key]; cursor.have {
			r.say(lineIDs{agent: a.AgentID}, "resumed", fmt.Sprintf("after_seq=%d", cursor.through))
			r.attachPromotions(a)
		} else {
			snapshot := answer.snapshots[key]
			if snapshot.err != nil {
				r.snapshotFailed(a, snapshot.err)
				continue
			}
			r.snapshot(a, snapshot.snapshot)
		}
		r.wg.Add(1)
		go r.pump(r.connection, a)
	}
	for _, t := range r.turns {
		if !t.ended {
			r.queueStatus(t.ids)
			r.attachLive(t)
		} else {
			r.settle(t)
		}
	}
	r.resumeInput()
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
	if j.inspection != nil {
		r.inspectionResult(result.Data, err)
		return
	}
	if j.reconnect {
		r.reconnected(result.Data.(reconnectAnswer), err)
		return
	}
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
		if j.promotionSweep {
			state := r.promotionTracking(j.ids)
			if state.stopped {
				return
			}
			state.stopped = true
			r.pending = slices.DeleteFunc(r.pending, func(p job) bool { return p.promotionSweep && p.ids == j.ids })
		}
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
	if operation == "promotion.request" {
		var request uuid.UUID
		switch v := result.Data.(type) {
		case session.PromotionResult:
			if result.Outcome == "admitted" {
				request = v.RequestID
			}
		case session.MutationView:
			if v.State == "resolved" && result.Outcome == "accepted" {
				request = v.RequestID
			}
		}
		if request != (uuid.UUID{}) {
			r.say(j.ids, "command", fmt.Sprintf("promotion.request admitted request=%s receipt=%d effect=%d", request, result.ReceiptSequence, result.EffectSequence))
			r.queuePromotionStatus(j.ids, request, false)
			return
		}
	}
	switch v := result.Data.(type) {
	case []session.PromotionView:
		r.promotionStatus(j, v)
	case session.PromotionResult:
		r.say(j.ids, "command", fmt.Sprintf("promotion.cancel %s request=%s", v.Outcome, v.RequestID))
		r.showPromotion(j.ids, v.View, false)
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
		if t := r.turns[j.ids.turn]; t != nil {
			if v.State == "recovery_pending" {
				delete(r.turns, j.ids.turn)
				r.resumeInput()
			} else if v.Result != nil {
				t.ended, t.outcome = true, v.Result.Outcome
				r.settle(t)
			}
		}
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
	if r.disconnected {
		r.say(lineIDs{}, "interrupt", "disconnected; detaching")
		r.exit, r.forced = true, true
		return
	}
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
func (r *runner) cursor(connection *connectionState, key cursorKey) (eventCursor, bool) {
	answer := make(chan eventCursor, 1)
	if !r.post(connection, func() { answer <- r.cursors[key] }) {
		return eventCursor{}, false
	}
	select {
	case cursor := <-answer:
		return cursor, cursor.have
	case <-connection.ctx.Done():
		return eventCursor{}, false
	}
}

// pump pages durable events and waits on Wake, never polling. Consecutive gaps
// without an applied page get only one recovery snapshot.
func (r *runner) pump(connection *connectionState, a *Agent) {
	defer r.wg.Done()
	key := cursorKey{a.AgentID, a.SessionID}
	recovered, woken := false, false
	for {
		cursor, ok := r.cursor(connection, key)
		if !ok {
			return
		}
		page, err := a.Session.Since(connection.ctx, cursor.through, 128)
		if errors.Is(err, session.ErrCursorGap) {
			second := recovered
			if !r.post(connection, func() {
				if second {
					r.say(lineIDs{agent: a.AgentID}, "cursor_gap:", "event stream stopped after another gap; next: /reconnect")
				} else {
					r.cause(lineIDs{agent: a.AgentID}, "cursor_gap", "")
				}
			}) || recovered {
				return
			}
			snapshot, err := a.Session.Snapshot(connection.ctx)
			if err != nil {
				r.post(connection, func() { r.snapshotFailed(a, err) })
				return
			}
			if !r.post(connection, func() { r.snapshot(a, snapshot) }) {
				return
			}
			recovered = true
			continue
		}
		if err != nil {
			if connection.ctx.Err() == nil {
				r.post(connection, func() {
					r.say(lineIDs{agent: a.AgentID}, "refused:", "event stream stopped: "+r.describe(err)+"; next: /reconnect")
				})
			}
			return
		}
		refreshPromotions := woken || page.ThroughSequence > cursor.through
		if !r.post(connection, func() {
			for _, e := range page.Events {
				r.event(e)
			}
			r.cursors[key] = eventCursor{through: page.ThroughSequence, have: true}
			if refreshPromotions {
				r.wakePromotions(a)
			}
		}) {
			return
		}
		recovered, woken = false, false
		if page.ThroughSequence == cursor.through {
			select {
			case <-page.Wake:
				woken = true
			case <-connection.ctx.Done():
				return
			}
		}
	}
}

func (r *runner) event(e session.Event) {
	ids := lineIDs{agent: e.AgentID, context: e.ContextID, turn: e.TurnID}
	switch v := e.Data.(type) {
	case session.ChecksNotice:
		r.writeService(renderChecksCause(ids, v.Cause, v.Outcome, v.ResourceState))
		if v.Cause.Code != "" && v.Cause.Code != "checks_finished" {
			code := checksCauseCode(v.Cause)
			live := v.Cause.LiveInHost != nil && *v.Cause.LiveInHost
			r.lastRefusal = &launcher.TimelineRow{Kind: "cause", AgentID: ids.agent, ContextID: ids.context, TurnID: ids.turn, ValidationID: v.Cause.RunID, Cause: &launcher.InspectionCause{Class: "refused", Code: code, Evidence: "recorded", LiveInHost: live}}
		}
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
		text := e.Type + " " + v.Outcome + " tool=" + v.ToolID.String()
		if v.Outcome != "ok" {
			text += fmt.Sprintf(" /cause {\"tool\":%q}", v.ToolID.String())
		}
		r.say(ids, "event", text)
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
		if t == nil && r.finalPrinted[ids.turn] {
			return
		}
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
	a := r.connection.Agents[0]
	ids := lineIDs{agent: a.AgentID, context: a.Contexts[0].ContextID}
	r.pending = append(r.pending, job{ids: ids, notice: event, command: session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: ids.context, Operation: "service.outages", Arguments: session.ServiceOutages{OutageID: outage}}})
}

// track attaches live text once per turn; the turn keeps its bound IDs.
func (r *runner) track(ids lineIDs) {
	r.origins[ids.turn] = ids
	if r.agents[ids.agent] == nil || r.owners[ids.context] != ids.agent {
		return
	}
	if r.turns[ids.turn] != nil {
		return
	}
	t := &turnState{ids: ids}
	r.turns[ids.turn] = t
	r.attachLive(t)
}

func (r *runner) attachLive(t *turnState) {
	if t.liveEpoch == r.epoch {
		return
	}
	t.liveEpoch, t.host, t.liveDone = r.epoch, r.connection.HostID, false
	r.wg.Add(1)
	go r.live(r.connection, r.agents[t.ids.agent].Session, t.ids)
}

// live forwards provisional text. A slow view reattaches and prints only the
// suffix beyond the bytes it already displayed.
func (r *runner) live(connection *connectionState, s session.Session, ids lineIDs) {
	defer r.wg.Done()
	for {
		snapshot, sub, err := s.LiveText(connection.ctx, ids.turn)
		if err != nil {
			r.post(connection, func() { r.liveDone(ids, err) })
			return
		}
		if !r.post(connection, func() { r.liveSnapshot(ids, snapshot.Text, snapshot.State) }) {
			if sub != nil {
				sub.Close()
			}
			return
		}
		if sub == nil {
			r.post(connection, func() { r.liveDone(ids, nil) })
			return
		}
		reading := true
		for reading {
			select {
			case delta, ok := <-sub.Deltas:
				if !ok {
					reading = false
				} else if !r.post(connection, func() { r.liveText(ids, delta.Text) }) {
					sub.Close()
					return
				}
			case <-connection.ctx.Done():
				sub.Close()
				return
			}
		}
		err = sub.Err()
		sub.Close()
		if !errors.Is(err, session.ErrReattachRequired) {
			r.post(connection, func() { r.liveDone(ids, err) })
			return
		}
	}
}

func (r *runner) liveSnapshot(ids lineIDs, text, state string) {
	t := r.turns[ids.turn]
	if t == nil {
		return
	}
	if len(text) < t.shown {
		if state != "provisional" {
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
	var checks *session.ChecksError
	if errors.As(err, &checks) {
		r.writeService(renderChecksCause(ids, checks.Cause, "", ""))
	} else if err != nil && !errors.Is(err, session.ErrFinished) && !errors.Is(err, session.ErrClosed) {
		r.say(ids, "live (provisional)", "stopped: "+r.describe(err))
	}
	t.liveDone = true
	r.settle(t)
}

// settle prints the durable answer only after both the recorded ending and
// the end of provisional text, so the two never interleave for one turn.
func (r *runner) settle(t *turnState) {
	if r.disconnected || !t.ended || !t.liveDone || t.finalAsked {
		return
	}
	t.finalAsked = true
	if r.finalPrinted == nil {
		r.finalPrinted = make(map[uuid.UUID]bool)
	}
	if t.outcome != "finished" {
		r.say(t.ids, "final (durable)", "none: the turn ended "+t.outcome)
		r.finalPrinted[t.ids.turn] = true
		delete(r.turns, t.ids.turn)
		r.resumeInput()
		return
	}
	ids, s, connection := t.ids, r.agents[t.ids.agent].Session, r.connection
	r.finals++
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		text, err := s.FinalText(connection.ctx, ids.turn)
		r.post(connection, func() {
			if err != nil {
				r.say(ids, "final (durable)", "unavailable: "+r.describe(err))
			} else {
				r.say(ids, "final (durable):", text)
			}
			r.finalPrinted[ids.turn] = true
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
