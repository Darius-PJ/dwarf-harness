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
	Name      string
	SessionID uuid.UUID
	Session   session.Session
	Contexts  []Context
}

// Context is an enabled context and its public display title.
type Context struct {
	ContextID         uuid.UUID
	Title             string
	UnknownHolds      int64
	UnknownHeldMicros string
	QuarantinedChecks int64
}

// Connection owns all views on one host transport. Run closes it on replacement,
// loss or exit; closing a view alone never closes a shared transport.
type Connection struct {
	Inspector        Inspector
	Tools            ToolOwner
	Services         ServiceOwner
	DisabledServices []launcher.ServiceConnection
	TaskLists        TaskListOwner
	Folders          FolderOwner
	FolderRecovery   []launcher.FolderRecovery
	CommandRecovery  []launcher.CommandRecovery
	HostID           uuid.UUID
	ConnectionID     uuid.UUID // original transport for unanswered owner commands
	Agents           []Agent
	Done             <-chan struct{}
	Err              func() error
	Stopping         func() bool // optional; the host has announced quiescing or stopped
	Shutdown         func(context.Context, func(string)) error
	Close            func()
	// Code returns a safe wire error token, or empty for a native error.
	Code func(error) string
	// HostLines is the executable's rendered host state and startup summary.
	HostLines string
	// Plain uses typed facts, never the text of HostLines.
	HostStatus *launcher.HostStatusResult
	Health     launcher.SessionHealth
	// ThroughSeq is the session list's ledger height. Reconnect must set
	// it so replayed starts aren't timed as if this window saw them live.
	ThroughSeq int64
}

// Format is a window's presentation choice, not a host or session setting.
type Format uint8

const (
	Plain Format = iota + 1
	Log
)

// Config wires Run to its owning host.
type Config struct {
	Format     Format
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

// ErrConfig refuses an invalid format, missing I/O, duplicate identities, or a connection without
// either enabled agents or an owner inspector.
var ErrConfig = errors.New("terminal: invalid configuration")

type runner struct {
	messages             messageBook
	names                map[uuid.UUID]string
	missingNames         map[uuid.UUID]int
	missingTitles        map[uuid.UUID]int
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
	titleRanks           map[titleKey]map[uuid.UUID]int
	selected             lineIDs
	latest               map[uuid.UUID]turnEnding
	turns                map[uuid.UUID]*turnState
	origins              map[uuid.UUID]lineIDs
	finalPrinted         map[uuid.UUID]bool // Retained across reconnects, released when Run ends.
	checkUpgradeShown    bool
	checkPolicyShown     bool
	cursors              map[cursorKey]eventCursor
	promotions           map[uuid.UUID]*promotionTracking
	unknownTools         *launcher.ToolsList
	pendingGive          *launcher.ToolsChange
	giveEpoch            uint64 // invalidates in-flight previews as well as displayed warnings
	unknownService       *launcher.ServicesList
	unknownRestore       *launcher.ToolsAttempt
	kept                 map[uuid.UUID]*keptMessage
	listStarts           map[uuid.UUID]ledger.RuntimeTaskListChanged
	paused               bool
	finals               int
	inflight             int
	exit                 bool
	forced               bool
	written              error
	notices              map[uuid.UUID]bool
	shutting             bool
	joins                map[outageJoin]bool
	shownOutages         map[outageJoin]bool
	connection           *connectionState
	epoch                uint64
	connectionDone       <-chan struct{}
	disconnected         bool
	connectionError      error
	running              *job
	inspectionQuery      inspectionCursor // owned by the serial command worker
	inspectionConnection *connectionState
	inspectionDiagnostic bool // worker: guards export before opening files
	diagnosticOn         bool // output runner: acknowledged mode for advice
	lastOutput           *message
	outputLine           []byte
	outputOrigin         lineIDs
	localCauses          uint64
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
	display    turnDisplay
	ids        lineIDs
	bound      uint64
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
	attempt *landAttempt
}

type promotionShown struct {
	view     session.PromotionView
	admitted bool // known request awaiting a view, including a lost cancel reply
	quiet    bool // an opening success not yet reported here
	missing  bool
}

func (p promotionShown) live() bool {
	return p.admitted || promotionLive(p.view)
}

type cursorKey struct{ agent, session uuid.UUID }

type eventCursor struct {
	through uint64
	have    bool
}

type finalAnswer struct {
	view session.TurnView
	text string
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
	giveEpoch        uint64
	serviceLookup    *launcher.ServicesChange
	kept             *keptMessage
	listDuration     string
	details          *message
	raw              bool
	passive          bool
	inspection       *inspectionCommand
	session          session.Session
	command          session.Command
	ids              lineIDs
	notice           session.Event
	final            bool
	refreshTurn      bool
	connection       *connectionState
	reconnect        bool
	cursors          map[cursorKey]eventCursor
	sweep            bool
	promotionSweep   bool
	promotionChanged bool
	opening          bool
	land             landAction
	validations      []validationUpdate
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
// /land reads its target and expectation in the worker, before submission.
func Run(ctx context.Context, cfg Config) error {
	r := &runner{
		cfg: cfg, notes: make(chan posted), jobs: make(chan *job), resume: make(chan struct{}, 1),
		turns: map[uuid.UUID]*turnState{}, origins: map[uuid.UUID]lineIDs{}, cursors: map[cursorKey]eventCursor{},
	}
	if (cfg.Format != Plain && cfg.Format != Log) || cfg.Input == nil || cfg.Output == nil || !r.bind(cfg.Connection) {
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
	if len(cfg.Connection.Agents) != 0 {
		first := cfg.Connection.Agents[0]
		r.selected = lineIDs{agent: first.AgentID, context: first.Contexts[0].ContextID}
	}
	if cfg.Format == Plain {
		r.opening(uuid.UUID{})
	} else {
		r.writeService(cfg.Connection.HostLines)
	}
	r.checkUpgrade(false)
	r.folderRecovery(cfg.Connection.FolderRecovery)
	r.commandRecovery(cfg.Connection.CommandRecovery)
	r.disabledServices(cfg.Connection.DisabledServices)
	for i := range cfg.Connection.Agents {
		r.start(&cfg.Connection.Agents[i])
	}
	if cfg.Format == Log {
		r.logMessage(message{ids: r.selected}, lineIDs{}, "ready", "selected "+r.selected.label()+" "+r.titles[r.selected.context]+"; commands: /context <agent> <context>, /status <turn>, /final <turn>, /cancel <turn>, /tools, /services, /changes [Agent] [before @N], /changes clear, /restore @N, /send <command JSON>, /timeline, /output, /cause, /spend, /tasks, /storage, /export, /more, /diagnostic, /help inspect, /reconnect, /shutdown, /quit")
	}
	// Finish already-read commands and final answers unless another interrupt
	// forces detachment. Connection loss retires their epoch without waiting.
	for !r.exit || !r.forced && (r.finals > 0 || r.inflight > 0 || len(r.pending) > 0) {
		var send chan *job
		var next *job
		if len(r.pending) > 0 && r.running == nil {
			j := r.pending[0]
			if j.details != nil && (r.disconnected || r.agents[j.ids.agent] == nil || r.owners[j.ids.context] != j.ids.agent) {
				r.pending = r.pending[1:]
				r.showDetails(*j.details, true, true)
				continue
			}
			if j.kept != nil && (r.kept[j.ids.agent] != j.kept || r.exit) {
				r.pending = r.pending[1:]
				if r.exit {
					r.dropKept(j.ids.agent)
				}
				continue
			}
			if !j.reconnect && j.inspection == nil && !j.tools() && !j.taskList() && !j.folder() && j.command.Operation != "host.shutdown" && !r.enabled(j.ids) {
				r.dropLand(j)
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
			r.dropGive()
			var err error
			if r.connection.Err != nil {
				err = r.connection.Err()
			}
			if err != nil {
				r.lost(err)
			} else if !r.shutting {
				if cfg.Format == Plain {
					r.flushLandingChecks()
					r.window("Host stopped; leaving this window.")
				} else {
					r.say(lineIDs{}, "host", "stopped")
				}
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
			if next.land == landRequest && next.command.Operation == "promotion.request" {
				attempt := r.promotions[next.ids.context].attempt
				attempt.phase, attempt.connection = landSent, next.connection.ConnectionID
			}
			r.pending = r.pending[1:]
			if next.kept != nil && next.command.Operation == "message.send" {
				delete(r.kept, next.ids.agent)
				text := "Sending your message for " + r.listSelector(next.ids) + " now."
				if next.kept.ended[next.kept.wait] {
					text = r.agentName(next.ids.agent) + "'s turn ended. " + text
				}
				r.report(turnMessage(next.ids), text)
			}
			r.running = next
			r.inflight++
			if !next.promotionSweep && strings.HasPrefix(next.command.Operation, "promotion.") {
				// A sweep ahead of this command might have failed after the
				// line was typed. Resume only once the command actually runs.
				state := r.promotionTracking(next.ids)
				if state.stopped {
					state.stopped = false
					if next.land != 0 || r.cfg.Format == Plain {
						r.queuePromotionStatus(next.ids, uuid.UUID{}, true)
					}
				}
			}
		case in := <-input:
			r.input(in)
		case <-cfg.Interrupts:
			if r.exit {
				r.forced = true
				if cfg.Format == Plain {
					m := message{}
					if r.running != nil {
						m.id("command", r.running.command.CommandID)
					}
					for _, j := range r.pending {
						m.id("command", j.command.CommandID)
					}
					r.report(m, "Leaving before the replies to your last commands arrived, so it is unknown whether they took effect. Open a window again and read /timeline before sending them again.")
				} else {
					r.say(lineIDs{}, "interrupt", "leaving without waiting for pending commands")
				}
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
	// Selections use only enabled bindings; names for earlier messages survive.
	if r.names == nil {
		r.names = make(map[uuid.UUID]string)
	}
	for id, a := range agents {
		if a.Name != "" {
			r.names[id] = a.Name
		}
	}
	for id, old := range r.titles {
		if _, enabled := titles[id]; !enabled {
			titles[id] = old
		}
	}
	r.agents, r.owners, r.titles = agents, owners, titles
	for _, a := range agents {
		r.indexTitles(a)
	}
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
	r.diagnosticOn = false
	ctx, cancel := context.WithCancel(r.ctx)
	r.connection = &connectionState{Connection: connection, ctx: ctx, cancel: cancel, epoch: r.epoch}
	r.connectionDone = connection.Done
	r.disconnected, r.connectionError = false, nil
	if connection.TaskLists != nil {
		for _, a := range connection.Agents {
			r.pending = append(r.pending, listStatusJob(a.AgentID, true))
		}
	}
}

func (r *runner) leave() {
	r.finishOutput()
	for agent := range r.kept {
		r.dropKept(agent)
	}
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
	if r.cfg.Format == Plain {
		m := turnMessage(ids)
		text := r.advice(&m, code)
		if _, inspection := inspectionCauses[code]; inspection {
			text = r.inspectionAdvice(code, r.messages.count+1, m)
		}
		if prefix == "/reconnect " {
			text = "Couldn't reconnect: " + text
		}
		r.report(m, text)
		return
	}
	r.say(ids, code+":", prefix+cause.Cause+"; next: "+cause.Next)
}

func (r *runner) unsent(j job, code string) {
	if j.details != nil {
		r.showDetails(*j.details, true, true)
		return
	}
	if r.cfg.Format == Plain {
		m := j.metadata(session.CommandResult{})
		if j.ids.turn != (uuid.UUID{}) {
			m.subject = turnMessage(j.ids).subject
		}
		r.report(m, r.advice(&m, code))
		return
	}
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
	if j.final || j.reconnect || j.inspection != nil || j.details != nil {
		return false
	}
	switch j.command.Operation {
	case "turn.status", "context.status", "service.status", "service.outages", "validation.status", "promotion.status", "promotion.prepare", "tools.list", "tools.preview", "services.list", "task_list.status", "folder.changes":
		return false
	default:
		return true
	}
}

func (j job) backgroundRead() bool {
	return j.sweep || j.promotionSweep || j.passive || j.notice.Type != ""
}

func (r *runner) lost(err error) {
	if r.disconnected {
		return
	}
	r.dropGive()
	r.cause(lineIDs{}, "host_connection_lost", "")
	r.flushLandingChecks()
	for _, j := range r.pending {
		r.dropLand(j)
		if j.kept == nil && (r.cfg.Format == Log || !j.backgroundRead()) {
			r.unsent(j, "not_sent")
		}
	}
	r.pending = nil
	if j := r.running; j != nil && !j.reconnect {
		r.dropLand(*j)
		if q, ok := j.command.Arguments.(launcher.ToolsList); ok && q.Attempt != nil {
			r.toolsLookupFailed(q.Attempt, launcher.Closed, "")
		} else if j.folder() {
			r.lostFolder(*j)
		} else if j.taskList() && j.mutation() {
			r.lostList(*j)
		} else if j.command.Operation == "services.change" {
			r.lostService(*j)
		} else if j.tools() && j.mutation() {
			r.lostTools(*j)
		} else if j.land != 0 && j.mutation() {
			r.lostLand(*j)
		} else if j.mutation() || j.details != nil {
			r.unsent(*j, "outcome_unknown")
		} else if r.cfg.Format == Plain {
			if !j.backgroundRead() {
				r.report(turnMessage(j.ids), "The connection ended before this read finished. Type /reconnect to try again.")
			}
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
		if r.cfg.Format == Plain {
			r.speak(t, true)
			if !t.ended {
				t.display.pause()
				t.display.incomplete = true
				if len(t.display.displayed) != 0 {
					r.report(turnMessage(t.ids), "Live text is incomplete here; it isn't a recorded answer.")
					t.display.displayed = nil
				}
			}
		} else if len(t.live) > 0 {
			r.logSpeech(t, t.live)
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
	opening := r.epoch == 1 && !r.cursors[cursorKey{a.AgentID, a.SessionID}].have
	source := turnUpdate
	if opening {
		source = turnOpening
	}
	listed := make(map[uuid.UUID]bool)
	serviceShown := false
	if r.cfg.Format == Plain {
		// A withheld check can share this snapshot's landing read.
		r.attachPromotions(a)
	}
	for _, row := range snapshot.Contexts {
		ids := lineIDs{agent: row.AgentID, context: row.ContextID}
		if r.cfg.Format == Log {
			r.logMessage(message{ids: ids, record: snapshot.ThroughSequence}, ids, "context", row.Title)
		}
		r.eligibilityView(ids, row.View.Eligibility)
		if r.cfg.Format == Plain {
			if !serviceShown && row.View.Service != nil {
				r.service(*row.View.Service, false)
				serviceShown = true
			}
		} else if row.View.Service != nil {
			r.writeService(renderServiceView(*row.View.Service) + renderServiceRecovery(row.View.Service.Recovery))
			r.remember(message{ids: lineIDs{agent: row.AgentID}, record: row.View.Service.ThroughSequence})
		}
		for _, turn := range row.View.Turns {
			listed[turn.TurnID] = true
			turnIDs := lineIDs{agent: row.AgentID, context: row.ContextID, turn: turn.TurnID}
			if r.cfg.Format == Plain && turn.Result != nil && r.turns[turn.TurnID] == nil {
				seq := uint64(turn.Result.EndingSequence)
				r.rememberEnding(turnIDs, seq)
				r.historical(turnIDs, &session.SnapshotTurn{Sequence: seq, TurnID: turn.TurnID, Result: *turn.Result}, opening)
				continue
			}
			if r.cfg.Format == Plain {
				r.observeView(turnIDs, turn)
				r.plainTurn(turnIDs, turn, source)
			} else {
				r.turnView(turnIDs, turn)
			}
			if turn.State == "recovery_pending" {
				r.origins[turn.TurnID] = turnIDs
			} else {
				r.track(turnIDs, turn.BoundSequence)
				if t := r.turns[turn.TurnID]; t != nil {
					if turn.Result != nil {
						r.finishTurn(t, *turn.Result, uint64(turn.Result.EndingSequence))
					} else if r.cfg.Format == Plain && t.display.start.IsZero() {
						t.display.incomplete = true
						t.display.resume()
					}
				}
			}
		}
		if last := row.LastTurn; last != nil {
			listed[last.TurnID] = true
			turnIDs := lineIDs{agent: row.AgentID, context: row.ContextID, turn: last.TurnID}
			r.rememberEnding(turnIDs, last.Sequence)
			v := last.Result
			if r.cfg.Format == Log {
				m := turnMessage(turnIDs)
				m.record = last.Sequence
				r.logMessage(m, turnIDs, "last-result", fmt.Sprintf("turn=%s sequence=%d outcome=%s reason=%s model_calls=%d tool_dispatches=%d; next: /final %s", last.TurnID, last.Sequence, v.Outcome, v.Reason, v.ModelCalls, v.ToolDispatches, last.TurnID))
			}
			if t := r.turns[last.TurnID]; t != nil {
				r.finishTurn(t, v, last.Sequence)
			} else if r.cfg.Format == Plain {
				r.historical(turnIDs, last, opening)
			}
		}
		for _, validation := range row.Validations {
			r.observeValidation(message{ids: ids, record: snapshot.ThroughSequence}, validation, true)
		}
	}
	ids := lineIDs{agent: a.AgentID}
	m := message{ids: ids, record: snapshot.ThroughSequence}
	if r.cfg.Format == Log {
		r.logMessage(m, ids, "snapshot", fmt.Sprintf("through_seq=%d", snapshot.ThroughSequence))
	} else if !serviceShown {
		r.report(m, "Service availability is unknown. Check /outages before new work.")
	}
	r.cursors[cursorKey{a.AgentID, a.SessionID}] = eventCursor{through: snapshot.ThroughSequence, have: true}
	if r.cfg.Format == Log {
		r.attachPromotions(a)
	}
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
	if r.cfg.Format == Plain {
		m := message{ids: lineIDs{agent: a.AgentID}, record: r.cursors[cursorKey{a.AgentID, a.SessionID}].through}
		r.report(m, r.advice(&m, failure))
		return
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

// A host drains its sessions after announcing quiescence. The connection's
// own Done still decides whether to report a clean stop or a lost connection.
func (r *runner) stoppedRead(err error) bool {
	return r.cfg.Format == Plain && r.connection.Stopping != nil && r.connection.Stopping() &&
		(errors.Is(err, session.ErrClosed) || r.code(err) == string(launcher.NotReady))
}

func (r *runner) code(err error) string {
	if r.connection != nil && r.connection.Code != nil {
		return r.connection.Code(err)
	}
	return ""
}

// say is for Log only. Plain reports carry the subject of the typed update.
func (r *runner) say(ids lineIDs, kind, text string) {
	r.logMessage(turnMessage(ids), ids, kind, text)
}

func (r *runner) logLine(ids lineIDs, kind, text string) {
	label := "[terminal]"
	if ids.agent != (uuid.UUID{}) {
		label = ids.label()
	}
	if r.written != nil || r.cfg.Output == nil {
		return
	}
	r.writeService(render(label, kind, text))
}

func (r *runner) writeService(text string) {
	if r.written != nil || r.cfg.Output == nil || text == "" {
		return
	}
	n, err := io.WriteString(r.cfg.Output, text)
	if err == nil && n != len(text) {
		err = io.ErrShortWrite
	}
	if err != nil {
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
		r.dropGive()
		if r.cfg.Format == Plain {
			r.window("Input exceeds 2 MiB; nothing was sent. Send a shorter message.")
			return
		}
		r.say(lineIDs{}, "refused:", "input line exceeds 2 MiB")
	case in.eof && !r.disconnected && r.cfg.Interactive && r.activeSelected():
		r.paused = true
		if r.cfg.Format == Plain {
			if t, ok := r.activeTurn(r.selected.context); ok && t != nil {
				m := turnMessage(t.ids)
				r.report(m, fmt.Sprintf("Input ended while turn @%d runs; reading resumes when it ends. /quit leaves this view.", r.messages.first(m.subject)))
			} else {
				r.report(message{ids: r.selected}, "Input ended while work is running; reading resumes when it ends.")
			}
			return
		}
		r.say(lineIDs{}, "input", "ended while the selected turn is active; reading resumes when it ends (/quit leaves)")
	case in.eof:
		if r.cfg.Format == Plain {
			r.window("Input ended; leaving without stopping the host.")
		} else {
			r.say(lineIDs{}, "input", "ended; detaching")
		}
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
	if name == "/tools" && (strings.TrimSpace(rest) == "confirm" || strings.TrimSpace(rest) == "cancel") {
		r.giveEpoch++
	} else {
		r.dropGive()
	}
	if name == "/details" {
		r.detailsLine(strings.TrimSpace(rest))
		return
	}
	if r.disconnected && name != "/reconnect" && name != "/context" && name != "/quit" {
		r.cause(lineIDs{}, "disconnected", "")
		return
	}
	if !strings.HasPrefix(line, "/") {
		if !utf8.ValidString(line) {
			if r.cfg.Format == Plain {
				r.window("Input isn't valid UTF-8; nothing was sent. Send UTF-8 text.")
				return
			}
			r.say(lineIDs{}, "refused:", "input is not valid UTF-8")
			return
		}
		ids := r.selected
		ids.turn = uuid.NewV7()
		r.prepare(ids, session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: ids.context, Operation: "message.send", Arguments: session.MessageSend{TurnID: ids.turn, Text: line, Artifacts: []ledger.ArtifactRef{}}})
		return
	}
	fields := strings.Fields(rest)
	if name == "/output" && len(fields) > 0 && strings.HasPrefix(fields[0], "@") {
		r.inspectReference(name, fields)
		return
	}
	if len(fields) == 1 && strings.HasPrefix(fields[0], "@") && !strings.Contains(fields[0], "/") {
		switch name {
		case "/cause":
			r.inspectReference(name, fields)
			return
		case "/context":
			m, ok := r.reference(fields[0])
			if !ok {
				return
			}
			if m.ids.context == (uuid.UUID{}) {
				m.ids.context = m.selection
			}
			if m.ids.context == (uuid.UUID{}) {
				r.wrongKind(m, "context to select")
				return
			}
			r.selectContext(m.ids)
			return
		}
	}
	switch name {
	case "/timeline", "/output", "/cause", "/spend", "/tasks", "/storage", "/export", "/more", "/diagnostic":
		r.inspectionLine(name, rest)
	case "/help":
		if r.cfg.Format == Plain && len(fields) == 0 {
			r.help()
			return
		}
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
			if r.cfg.Format == Plain {
				r.window("This command isn't available here; nothing was sent. Open a new terminal window.")
				return
			}
			r.cause(lineIDs{}, "unavailable", "/reconnect ")
			return
		}
		r.pending = append(r.pending, job{reconnect: true})
	case "/shutdown":
		if len(fields) != 0 || r.connection.Shutdown == nil {
			if r.cfg.Format == Plain {
				r.window("This command isn't available here; nothing was sent. Open a new terminal window.")
				return
			}
			cause := HostCauseFor("unavailable")
			r.say(lineIDs{}, "refused:", "host.shutdown unavailable: "+cause.Cause+"; next: "+cause.Next)
			return
		}
		r.shutting = true
		r.pending = append(r.pending, job{command: session.Command{Operation: "host.shutdown"}})
	case "/context":
		ids, ok := r.selection(name, r.resolveContext(name, rest, fields))
		if !ok {
			return
		}
		r.selectContext(ids)
	case "/status", "/cancel", "/final":
		r.turnCommand(name, rest, fields)
	case "/land":
		r.landLine(rest, fields)
	case "/tools":
		r.toolsLine(rest, fields)
	case "/services":
		r.servicesLine(rest)
	case "/changes", "/restore":
		r.folderLine(name, fields)
	case "/continue":
		r.listLine(fields)
	case "/service":
		q := session.ServiceStatus{}
		if len(fields) != 0 {
			ids, ok := r.selection(name, r.resolveService(fields))
			if !ok {
				return
			}
			q.AgentID = ids.agent
		}
		r.queue(r.selected, session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: r.selected.context, Operation: "service.status", Arguments: q})
	case "/outages":
		if len(fields) != 0 {
			if r.cfg.Format == Plain {
				r.window("/outages takes no arguments.")
				return
			}
			r.say(lineIDs{}, "refused:", "/outages takes no arguments")
			return
		}
		r.queue(r.selected, session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: r.selected.context, Operation: "service.outages", Arguments: session.ServiceOutages{}})
	case "/send":
		command, err := DecodeCommand([]byte(rest))
		if err != nil {
			if r.cfg.Format == Plain {
				text := plainCause("invalid_command", "", 0, false)
				if refusal, ok := errors.AsType[*RefusalError](err); ok {
					text = escape(refusal.Error())
				}
				r.window("Command refused: " + text)
				return
			}
			r.say(lineIDs{}, "refused:", r.describe(err))
			return
		}
		agent, ok := r.owners[command.ContextID]
		if !ok {
			if r.cfg.Format == Plain {
				r.window("/send names a context that isn't enabled. Type /help for choices.")
				return
			}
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
		if j := r.queue(ids, command); j != nil {
			j.raw = true
		}
	default:
		if r.cfg.Format == Plain {
			r.window("Unknown command; nothing was sent. Type /help.")
			return
		}
		r.say(lineIDs{}, "refused:", "unknown command; use /context, /status, /final, /cancel, /tools, /services, /changes, /restore, /service, /outages, /send, /timeline, /output, /cause, /spend, /tasks, /storage, /export, /more, /diagnostic, /help inspect, /reconnect, /shutdown or /quit")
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
func (r *runner) prepare(ids lineIDs, command session.Command) *job {
	if command.Operation == "message.send" && r.kept[ids.agent] != nil {
		r.secondMessage(ids)
		return nil
	}
	if !r.enabled(ids) {
		return nil
	}
	read := session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: ids.context, Operation: "context.status", Arguments: session.ContextStatus{}}
	if command.Operation == "turn.cancel" {
		read.Operation, read.Arguments = "turn.status", session.TurnStatus{TurnID: ids.turn}
	}
	result, err := r.agents[ids.agent].Session.Do(r.connection.ctx, read)
	if err != nil {
		if r.cfg.Format == Plain {
			r.refused(job{ids: ids, command: command}, result, err)
			return nil
		}
		r.say(ids, "refused:", command.Operation+" "+r.describe(err))
		return nil
	}
	switch view := result.Data.(type) {
	case session.ContextView:
		for _, turn := range view.Turns {
			r.observeView(ids, turn)
		}
		command.Expected = &session.ExpectedEntity{Kind: "context", ID: ids.context, Revision: int64(view.Revision)}
	case session.TurnView:
		r.observeView(ids, view)
		command.Expected = &session.ExpectedEntity{Kind: "continuation", ID: ids.turn, Revision: view.OwnerVersion}
	default:
		if r.cfg.Format == Plain {
			r.refused(job{ids: ids, command: command}, result, ErrConfig)
			return nil
		}
		r.say(ids, "refused:", command.Operation+" "+r.describe(ErrConfig))
		return nil
	}
	return r.queue(ids, command)
}

// The notice is per window, not per connection. In particular a reconnect
// cannot announce an upgrade twice, or promise a sandbox on an older host.
func (r *runner) checkUpgrade(submitting bool) {
	if r.checkUpgradeShown {
		return
	}
	switch r.connection.Health.CheckUpgrade {
	case "request":
		if !submitting {
			return
		}
	case "startup":
	case "resumed":
		r.window("A landing you had asked for resumed and upgraded this colony. Older builds won't open it any more; nothing in it is lost.")
		r.checkUpgradeShown = true
		return
	default:
		return
	}
	r.window("Recording a check request upgrades this colony. Older builds won’t open it. Keep a backup made with the host stopped if you need to go back.")
	r.checkUpgradeShown = true
}

// Print on the event loop before the command can reach the worker. A status
// read, cancelled landing or failed preparation does not submit a request.
func (r *runner) checkSubmission(operation string) {
	switch operation {
	case "promotion.request", "validation.request", "validation.reproduce":
		r.checkUpgrade(true)
		if !r.checkPolicyShown {
			r.window("Your tests run in an offline sandbox. Go builds and output conversion still run under your account.")
			r.window("Tests that need the network, another program or files outside the copy can stop a landing. See ‘Landing a change’ in the README.")
			r.checkPolicyShown = true
		}
	}
}

func (r *runner) queue(ids lineIDs, command session.Command) *job {
	if command.Operation == "message.send" && r.kept[ids.agent] != nil {
		r.secondMessage(ids)
		return nil
	}
	if r.enabled(ids) {
		r.checkSubmission(command.Operation)
		r.pending = append(r.pending, job{command: command, ids: ids})
		return &r.pending[len(r.pending)-1]
	}
	return nil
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
		next := &promotionTracking{session: sessionID, shown: make(map[uuid.UUID]promotionShown)}
		if state != nil {
			next.attempt = state.attempt
		}
		state = next
		r.promotions[ids.context] = state
	}
	return state
}

// A failed sweep or a replacement connection retires every outstanding
// targeted read, not the live requests that made those reads necessary.
func (state *promotionTracking) clearMissing() {
	for id, shown := range state.shown {
		if shown.missing {
			shown.missing = false
			state.shown[id] = shown
		}
	}
}

func (r *runner) attachPromotions(a *Agent) {
	for _, c := range a.Contexts {
		ids := lineIDs{agent: a.AgentID, context: c.ContextID}
		state := r.promotionTracking(ids)
		state.stopped = false
		state.clearMissing()
		if j := r.queuePromotionStatus(ids, uuid.UUID{}, false); j != nil {
			j.opening = true
		}
	}
}

func landingPending(v session.PromotionView) bool {
	return v.State == "pending" || v.State == "finalizing"
}

func promotionLive(v session.PromotionView) bool {
	return landingPending(v) || v.CheckStopping
}

func (r *runner) wakePromotions(a *Agent) {
	for _, c := range a.Contexts {
		ids := lineIDs{agent: a.AgentID, context: c.ContextID}
		state := r.promotionTracking(ids)
		if state.stopped {
			continue
		}
		// The discovery read may find a landing still running just as the
		// last wake passes. Follow it until we have applied that reply.
		if j := r.running; j != nil && j.ids == ids && len(j.validations) != 0 {
			r.queuePromotionStatus(ids, uuid.UUID{}, true)
			continue
		}
		for _, shown := range state.shown {
			if shown.live() {
				r.queuePromotionStatus(ids, uuid.UUID{}, true)
				break
			}
		}
	}
}

// Only pending reads are deduplicated: a wake during an in-flight read owes
// one further read, otherwise a completion just past that read could be lost.
func (r *runner) queuePromotionStatus(ids lineIDs, request uuid.UUID, changed bool) *job {
	if r.agents[ids.agent] == nil || r.owners[ids.context] != ids.agent || r.promotionTracking(ids).stopped {
		return nil
	}
	for i := range r.pending {
		j := &r.pending[i]
		if j.promotionSweep && j.ids == ids && j.command.Arguments.(session.PromotionStatus).RequestID == request {
			j.promotionChanged = len(j.validations) != 0 || j.promotionChanged && changed
			return j
		}
	}
	r.pending = append(r.pending, job{ids: ids, promotionSweep: true, promotionChanged: changed, command: session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: ids.context, Operation: "promotion.status", Arguments: session.PromotionStatus{RequestID: request}}})
	return &r.pending[len(r.pending)-1]
}

func (r *runner) showPromotion(j job, v session.PromotionView, pending bool) {
	state := r.promotionTracking(j.ids)
	previous := state.shown[v.RequestID]
	old := previous.view
	m := landingMessage(j.ids, v)
	if r.cfg.Format == Log {
		if !j.promotionChanged || old.State != v.State || old.Phase != v.Phase || old.Reason != v.Reason || old.Visibility != v.Visibility || old.CheckStopping != v.CheckStopping {
			r.writeService(renderPromotionView(j.ids, v))
			r.remember(m)
		}
	} else {
		n := r.messages.count + 1
		historical := j.opening && !previous.admitted && !landingPending(old)
		text := r.landingText(m, v, n, historical)
		// Compare both with the same reference number: a phase transition
		// alone may not say anything new. Explicit reads always answer.
		same := j.promotionSweep && !previous.admitted && old.RequestID == v.RequestID && r.landingText(landingMessage(j.ids, old), old, n, historical) == text
		if j.land == landRequest && (landingPending(v) || j.command.Arguments.(session.PromotionStatus).RequestID != (uuid.UUID{})) {
			same = false
		}
		if !same {
			previous.quiet = j.opening && !previous.admitted && old.RequestID == (uuid.UUID{}) && !v.CheckStopping &&
				v.Visibility == "released" && len(v.Checks) == 0 && v.Reason == "" && (v.State == "accepted" || v.State == "no_change")
		}
		// An event can catch the opening read already holding its result.
		// Announce that success once, but not on an unrelated check or gap.
		if previous.quiet && slices.ContainsFunc(j.validations, func(c validationUpdate) bool {
			return v.ValidationID != (uuid.UUID{}) && v.ValidationID == c.view.ValidationID
		}) {
			previous.quiet, same = false, false
		}
		if !same && !previous.quiet {
			if pending && !landingPending(v) {
				if first := r.messages.first(m.subject); first < n {
					text = fmt.Sprintf("the landing from @%d ended: %s", first, text)
				} else {
					text = "another landing of this context ended: " + text
				}
			}
			if j.land == landCancel && j.command.Operation == "promotion.status" {
				text += fmt.Sprintf("\nTo cancel this one: /land cancel @%d", n)
			}
			r.report(m, text)
		}
	}
	previous.view, previous.admitted = v, false
	state.shown[v.RequestID] = previous
}

func (r *runner) awaitingLanding(ids lineIDs) bool {
	if a := r.promotionTracking(ids).attempt; a != nil && a.phase == landUnknown {
		return true
	}
	request := func(j job) bool {
		return j.ids.context == ids.context && j.command.Operation == "promotion.request"
	}
	return r.running != nil && request(*r.running) || slices.ContainsFunc(r.pending, request)
}

func (r *runner) promotionStatus(j job, views []session.PromotionView) {
	state := r.promotionTracking(j.ids)
	status, read := j.command.Arguments.(session.PromotionStatus)
	all := read && status.RequestID == (uuid.UUID{})
	if read && !all {
		if shown := state.shown[status.RequestID]; shown.missing {
			shown.missing = false
			state.shown[status.RequestID] = shown
		}
	}
	// Rows come in admission order, so the previous ending can come first.
	// A targeted read or cancellation may omit another admission entirely.
	listed := make(map[uuid.UUID]bool)
	pending := r.cfg.Format == Plain && r.awaitingLanding(j.ids)
	for _, v := range views {
		listed[v.RequestID] = true
		pending = pending || landingPending(v)
	}
	if r.cfg.Format == Plain && !pending {
		for id, shown := range state.shown {
			if !listed[id] && (shown.admitted || landingPending(shown.view)) {
				pending = true
				break
			}
		}
	}
	for _, v := range views {
		r.showPromotion(j, v, pending)
	}
	r.unpairedChecks(j.validations, views)
	if all {
		for id, shown := range state.shown {
			if !listed[id] && shown.live() && !shown.missing && r.queuePromotionStatus(j.ids, id, false) != nil {
				shown.missing = true
				state.shown[id] = shown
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
			} else if j.tools() {
				result.Data, err = j.runTools(ctx)
			} else if j.folder() {
				result.Data, err = j.runFolder(ctx)
			} else if j.taskList() {
				result.Data, err = j.runList(ctx)
			} else if j.command.Operation == "host.shutdown" {
				err = j.connection.Shutdown(ctx, func(state string) {
					r.post(j.connection, func() {
						if r.cfg.Format == Log {
							r.say(lineIDs{}, "host", state)
							return
						}
						if state != "ready" {
							r.window(hostState(state))
						}
					})
				})
			} else if j.session == nil {
				err = ErrConfig
			} else if j.details != nil {
				result.Data, err = currentDetails(ctx, j)
			} else if j.refreshTurn {
				result.Data, err = j.session.Snapshot(ctx)
			} else if _, ok := j.command.Arguments.(session.ServiceOutages); ok {
				result, err = collectServiceOutages(ctx, j.session, j.command)
			} else {
				result, err = j.session.Do(ctx, j.command)
			}
			if j.final && !j.refreshTurn && err == nil {
				view, ok := result.Data.(session.TurnView)
				if !ok {
					err = ErrConfig
				} else {
					answer := finalAnswer{view: view}
					if view.Result != nil && view.Result.Outcome == "finished" {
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
	r.dropGive()
	r.leave()
	r.finals = 0
	r.install(answer.connection)
	selectionLost := r.agents[r.selected.agent] == nil || r.owners[r.selected.context] != r.selected.agent
	if selectionLost {
		r.selected = lineIDs{}
	}
	if r.cfg.Format == Plain {
		r.opening(oldHost)
	} else {
		r.say(lineIDs{}, "host", answer.connection.HostID.String()+" reconnected")
		if oldHost != answer.connection.HostID {
			r.writeService(answer.connection.HostLines)
		}
	}
	if selectionLost {
		r.cause(lineIDs{}, "selection_unavailable", "")
	}
	r.checkUpgrade(false)
	r.folderRecovery(answer.connection.FolderRecovery)
	r.commandRecovery(answer.connection.CommandRecovery)
	r.disabledServices(answer.connection.DisabledServices)
	if r.unknownService != nil {
		r.pending = slices.Insert(r.pending, 0, serviceListJob(*r.unknownService))
	}
	r.resumeLandings()
	if r.unknownRestore != nil {
		q := launcher.FolderChanges{Attempt: r.unknownRestore}
		r.pending = slices.Insert(r.pending, 0, job{command: session.Command{Operation: "folder.changes", Arguments: q}})
	}
	if r.unknownTools != nil {
		r.pending = slices.Insert(r.pending, 0, toolsListJob(*r.unknownTools))
	}
	for turn, t := range r.turns {
		if r.cfg.Format == Plain {
			r.speak(t, true)
			if !t.ended {
				t.display.pause()
				t.display.incomplete = true
			}
		}
		if t.host != answer.connection.HostID {
			if r.cfg.Format == Plain {
				r.flushTools(t)
			}
			if t.shown != 0 && r.cfg.Format == Plain {
				m := turnMessage(t.ids)
				m.id("old_host_id", t.host)
				r.report(m, r.advice(&m, "live_stream_lost"))
			} else if t.shown != 0 {
				r.cause(t.ids, "live_stream_lost", "")
			}
			t.live, t.shown = nil, 0
		} else if len(t.live) > 0 {
			r.logSpeech(t, t.live)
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
			if r.cfg.Format == Log {
				r.say(lineIDs{agent: a.AgentID}, "resumed", fmt.Sprintf("after_seq=%d", cursor.through))
			}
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

func mutationWitness(view session.MutationView) string {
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
	return text
}

func (r *runner) result(j job, result session.CommandResult, err error) {
	r.inflight--
	if j.details != nil {
		m, ok := result.Data.(message)
		if !ok {
			m = *j.details
		}
		r.showDetails(m, true, err != nil)
		return
	}
	if j.inspection != nil {
		r.inspectionResult(result.Data.(inspectionReply), err)
		return
	}
	if j.reconnect {
		r.reconnected(result.Data.(reconnectAnswer), err)
		return
	}
	if j.tools() {
		r.toolsResult(j, result, err)
		return
	}
	if j.folder() {
		r.folderResult(j, result, err)
		return
	}
	if j.taskList() {
		r.listResult(j, result, err)
		return
	}
	if err != nil && j.command.Operation == "message.send" && r.keepMessage(j, err) {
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
	if j.land == landRequest && operation == "promotion.status" {
		j.promotionSweep = true
	}
	if err != nil {
		if j.land == landRequest {
			switch operation {
			case "promotion.prepare":
				r.dropLand(j)
			case "promotion.request":
				if !r.landRefused(err) {
					r.landUnanswered(j, result)
					return
				}
				r.promotionTracking(j.ids).attempt = nil
			}
		}
		if j.promotionSweep {
			state := r.promotionTracking(j.ids)
			if state.stopped && j.land == 0 {
				return
			}
			state.stopped = true
			state.clearMissing()
			r.unpairedChecks(j.validations, nil)
			r.pending = slices.DeleteFunc(r.pending, func(p job) bool {
				if p.promotionSweep && p.ids == j.ids {
					r.unpairedChecks(p.validations, nil)
					return true
				}
				return false
			})
		}
		if r.cfg.Format == Plain {
			r.refused(j, result, err)
			return
		}
		if j.promotionSweep {
			r.say(j.ids, "refused:", operation+" "+r.describe(err))
		} else {
			text := operation + " " + r.describe(err)
			if q, ok := j.command.Arguments.(session.PromotionPrepare); ok && q.Attempt != nil && r.code(err) == "unavailable" {
				text += "; restart the host before checking this request again"
			}
			r.reply(j.metadata(result), "refused:", text)
		}
		if view, ok := result.Data.(session.EligibilityView); ok {
			r.eligibilityView(j.ids, &view)
		}
		if view, ok := result.Data.(session.MutationView); ok && view.State != "" {
			r.reply(j.metadata(result), "request", mutationWitness(view))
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
		if j.land == landRequest && request != j.command.CommandID {
			r.landUnanswered(j, result)
			return
		}
		if request != (uuid.UUID{}) {
			if j.land == landRequest {
				r.promotionTracking(j.ids).attempt = nil
				r.followLanding(j.ids, request)
				if r.cfg.Format == Plain {
					return
				}
			}
			m := j.metadata(result)
			m.subject = launcher.InspectCause{Kind: "landing", ID: request}
			m.id("landing", request)
			r.reply(m, "command", fmt.Sprintf("promotion.request admitted request=%s receipt=%d effect=%d", request, result.ReceiptSequence, result.EffectSequence))
			if j.land == landRequest {
				return
			}
			if r.cfg.Format == Plain {
				shown := r.promotionTracking(j.ids).shown
				if _, known := shown[request]; !known {
					shown[request] = promotionShown{admitted: true}
				}
			}
			r.queuePromotionStatus(j.ids, request, false)
			return
		}
	}
	switch v := result.Data.(type) {
	case session.PromotionPrepareResult:
		if a := j.command.Arguments.(session.PromotionPrepare).Attempt; a != nil {
			r.landLookup(j.ids, *a, v.AttemptState)
		} else {
			r.landPrepared(j.ids, v)
		}
	case []session.PromotionView:
		if j.land == landCancel {
			r.landCandidates(j, v)
		} else {
			r.promotionStatus(j, v)
		}
	case session.PromotionResult:
		m := j.metadata(result)
		m.subject = launcher.InspectCause{Kind: "landing", ID: v.RequestID}
		if j.land == landCancel && r.cfg.Format == Plain {
			switch v.Outcome {
			case "too_late":
				r.report(m, "Too late to cancel this landing.")
			case "already_terminal":
				r.report(m, "This landing had already ended; nothing was cancelled.")
			}
		} else {
			r.reply(m, "command", fmt.Sprintf("promotion.cancel %s request=%s", v.Outcome, v.RequestID))
		}
		r.promotionStatus(j, []session.PromotionView{v.View})
	case session.Snapshot:
		r.refreshedTurn(j, v)
	case finalAnswer:
		r.observeView(j.ids, v.view)
		if r.cfg.Format == Plain {
			if v.view.Result != nil && v.view.Result.Outcome == "finished" {
				m := turnMessage(j.ids)
				m.turnRevision, m.record = v.view.OwnerVersion, uint64(v.view.Result.EndingSequence)
				r.recordedAnswer(m, v.text, false, nil)
			} else {
				r.plainTurn(j.ids, v.view, turnFinal)
			}
		} else if v.view.Result != nil && v.view.Result.Outcome == "finished" {
			r.say(j.ids, "final (durable):", v.text)
		} else {
			r.say(j.ids, "final (durable)", "none: state="+v.view.State)
		}
	case session.ValidationView:
		r.validation(j.metadata(result), v, false)
	case session.ServiceView:
		if r.cfg.Format == Plain {
			r.service(v, !j.passive)
			return
		}
		r.writeService(renderServiceView(v) + renderServiceRecovery(v.Recovery))
		r.remember(message{ids: lineIDs{agent: v.AgentID}, record: v.ThroughSequence})
	case outageListing:
		if r.cfg.Format == Plain {
			r.outages(j, v)
			return
		}
		switch notice := j.notice.Data.(type) {
		case ledger.RuntimeServiceOutageNotice:
			r.say(lineIDs{}, "event", fmt.Sprintf("%s notice=%s outage=%s", j.notice.Type, notice.NoticeID, notice.OutageID))
		case ledger.RuntimeServiceAgentChanged:
			r.say(lineIDs{}, "event", fmt.Sprintf("outage.updated outage=%s agent=%s generation=%d", notice.OutageID, notice.AgentID, notice.Generation))
		}
		r.writeService(renderServiceOutages(v.page.Rows, v.page.ThroughSequence))
		for _, row := range v.page.Rows {
			m := message{ids: lineIDs{agent: row.AgentID}, record: v.page.ThroughSequence}
			m.id("outage_id", row.OutageID)
			m.id("cause_id", row.CauseID)
			r.remember(m)
		}
		if v.changed {
			r.say(lineIDs{}, "outages", "list changed; partial results, run /outages again")
		} else if len(v.page.Rows) == 0 {
			r.say(lineIDs{}, "outages", "none")
		}
	case session.TurnView:
		if r.cfg.Format == Plain && !j.raw {
			r.observeView(j.ids, v)
			r.eligibilityView(j.ids, v.Eligibility)
			source := turnRequested
			if j.sweep {
				source = turnUpdate
			}
			r.plainTurn(j.ids, v, source)
		} else {
			r.turnView(j.ids, v)
		}
		if t := r.turns[j.ids.turn]; t != nil {
			if v.Result != nil {
				r.finishTurn(t, *v.Result, uint64(v.Result.EndingSequence))
			} else if r.cfg.Format == Plain && !t.ended {
				t.display.resume()
			}
		}
	case session.ContextView:
		r.reply(message{ids: j.ids, contextRevision: int64(v.Revision), record: v.ThroughSequence}, "context", fmt.Sprintf("revision=%d turns=%d", v.Revision, len(v.Turns)))
		r.eligibilityView(j.ids, v.Eligibility)
		if v.Service != nil {
			if r.cfg.Format == Plain {
				r.service(*v.Service, true)
			} else {
				r.writeService(renderServiceView(*v.Service) + renderServiceRecovery(v.Service.Recovery))
				r.remember(message{ids: lineIDs{agent: v.Service.AgentID}, record: v.Service.ThroughSequence})
			}
		}
		for _, turn := range v.Turns {
			r.turnView(lineIDs{agent: j.ids.agent, context: j.ids.context, turn: turn.TurnID}, turn)
		}
	default:
		m := j.metadata(result)
		if r.cfg.Format == Plain && !j.raw {
			if operation == "message.send" && (result.Outcome == "applied" || result.Outcome == "accepted") {
				r.acceptedMessage(m)
				return
			}
			if operation == "turn.cancel" {
				m.subject = turnMessage(j.ids).subject
				n := r.messages.first(m.subject)
				switch result.Outcome {
				case "accepted", "applied":
					r.report(m, fmt.Sprintf("Stop requested for turn @%d; it hasn't ended yet.", n))
					return
				case "too_late":
					r.report(m, fmt.Sprintf("Turn @%d already ended; no later turn was cancelled. See /status @%d.", n, r.messages.count+1))
					return
				}
			}
			r.report(m, fmt.Sprintf("This reply doesn't confirm success. Check /cause @%d before new work.", r.messages.count+1))
			return
		}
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
		r.reply(m, "command", text)
	}
}

func (r *runner) turnView(ids lineIDs, v session.TurnView) {
	r.observeView(ids, v)
	r.eligibilityView(ids, v.Eligibility)
	m := turnMessage(ids)
	m.record, m.turnRevision = v.BoundSequence, v.OwnerVersion
	if v.Result != nil {
		m.record = uint64(v.Result.EndingSequence)
	}
	if v.State == "recovery_pending" {
		r.reply(m, "unresumable", fmt.Sprintf("recovery pending; saved_phase=%s wait_reason=%s owner_version=%d generation=%d; no resume is offered%s", v.SavedPhase, v.WaitReason, v.OwnerVersion, v.Generation, r.onlineRecovery(ids)))
		return
	}
	r.reply(m, "status", fmt.Sprintf("state=%s reason=%s model_calls=%d tool_dispatches=%d", v.State, v.Reason, v.ModelCalls, v.ToolDispatches))
	if v.OwnerVersion != 0 {
		r.reply(m, "owner", fmt.Sprintf("phase=%s wait_reason=%s version=%d generation=%d", v.SavedPhase, v.WaitReason, v.OwnerVersion, v.Generation))
	}
}

func (r *runner) eligibilityView(ids lineIDs, v *session.EligibilityView) {
	if r.cfg.Format == Plain {
		r.eligibility(ids, v, false)
		return
	}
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

func (r *runner) activeSelected() bool {
	t, consistent := r.activeTurn(r.selected.context)
	return t != nil || !consistent
}

func (r *runner) interrupt() {
	r.dropGive()
	if r.disconnected {
		if r.cfg.Format == Plain {
			r.window("Leaving this disconnected view; no cancellation was sent.")
		} else {
			r.say(lineIDs{}, "interrupt", "disconnected; detaching")
		}
		r.exit, r.forced = true, true
		return
	}
	t, consistent := r.activeTurn(r.selected.context)
	if !consistent {
		if r.cfg.Format == Plain {
			r.report(message{ids: r.selected}, "This window can't identify the current turn; no stop was sent. Type /reconnect.")
			return
		}
		r.say(r.selected, "refused:", "multiple running turns observed; use a turn UUID")
		return
	}
	if t != nil {
		if r.cfg.Format == Log {
			r.say(t.ids, "interrupt", "cancellation requested")
		}
		r.prepare(t.ids, session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: t.ids.context, Operation: "turn.cancel", Arguments: session.TurnCancel{TurnID: t.ids.turn}})
		return
	}
	if r.cfg.Format == Plain {
		r.window("Leaving this view; the host stays running.")
	} else {
		r.say(lineIDs{}, "interrupt", "idle prompt; detaching")
	}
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
				if r.cfg.Format == Plain {
					r.gap(a.AgentID)
				}
				if second && r.cfg.Format == Plain {
					r.report(message{ids: lineIDs{agent: a.AgentID}, record: cursor.through}, "Updates stopped after another gap; this view is incomplete. Type /reconnect.")
				} else if second {
					r.say(lineIDs{agent: a.AgentID}, "cursor_gap:", "event stream stopped after another gap; next: /reconnect")
				} else {
					r.cause(lineIDs{agent: a.AgentID}, "cursor_gap", "")
				}
			}) || recovered {
				return
			}
			snapshot, err := a.Session.Snapshot(connection.ctx)
			if err != nil {
				r.post(connection, func() {
					if !r.stoppedRead(err) {
						r.snapshotFailed(a, err)
					}
				})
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
					if r.stoppedRead(err) {
						return
					}
					if r.cfg.Format == Plain {
						r.gap(a.AgentID)
						r.report(message{ids: lineIDs{agent: a.AgentID}, record: cursor.through}, "Updates stopped; this view is incomplete. Type /reconnect before new work.")
						return
					}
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
	m := turnMessage(ids)
	m.record, m.session = e.Sequence, e.ExecutionSessionID
	m.id("operation_id", e.OperationID)
	switch v := e.Data.(type) {
	case session.TaskListChange:
		r.listEvent(m, v)
	case session.OnlineNotice:
		r.onlineEvent(toolMessage(m, r.finishTool(ids, v.ToolID).start, v.ToolID), v)
	case session.CommandNotice:
		r.commandEvent(m, v)
	case session.FolderNotice:
		r.folderEvent(m, v)
	case session.WebNotice:
		r.webEvent(m, v)
	case session.WebSearched:
		m = toolMessage(m, r.finishTool(ids, v.ToolID).start, v.ToolID)
		if r.cfg.Format == Log {
			r.logMessage(m, ids, "event", "web.searched "+toolsLogList(v))
		} else {
			r.report(m, searchText(r.agentName(ids.agent), launcher.WebSearched(v)))
		}
	case ledger.TaskBinding:
		if r.cfg.Format == Plain {
			r.report(m, r.agentName(ids.agent)+" marked "+r.title(ids)+" done. That is the agent's word, not a check result or a landing.")
		} else {
			r.logMessage(m, ids, "continue", fmt.Sprintf("action=task.completed agent=%s task=%s turn=%s state=completed", ids.agent, v.TaskID, ids.turn))
		}
	case session.ChecksNotice:
		r.checks(m, e.Type, v)
		if v.Cause.Code != "" && v.Cause.Code != "checks_finished" {
			code := checksCauseCode(v.Cause)
			live := v.Cause.LiveInHost != nil && *v.Cause.LiveInHost
			r.lastRefusal = &launcher.TimelineRow{Kind: "cause", AgentID: ids.agent, ContextID: ids.context, TurnID: ids.turn, ValidationID: v.Cause.RunID, Cause: &launcher.InspectionCause{Class: "refused", Code: code, Evidence: "recorded", LiveInHost: live}}
		}
	case session.ValidationView:
		r.observeValidation(m, v, false)
	case session.ValidationHookRefusal:
		if r.cfg.Format == Plain {
			r.report(m, hookRefusalText(quoteValue(v.HookID)))
		} else {
			r.logMessage(m, ids, "validation", fmt.Sprintf("hook=%s refused reason=%s; review the hook's check definition and validation settings", v.HookID, v.Reason))
		}
	case ledger.RuntimeServiceAgentChanged:
		if e.Type == "service.changed" {
			a := r.agents[v.AgentID]
			ids := lineIDs{agent: a.AgentID, context: a.Contexts[0].ContextID}
			if j := r.queue(ids, session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: ids.context, Operation: "service.status", Arguments: session.ServiceStatus{}}); j != nil {
				j.passive = true
			}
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
		if r.cfg.Format == Plain {
			r.eligibility(ids, &v, true)
			return
		}
		r.logMessage(m, ids, "event", e.Type)
		r.eligibilityView(ids, &v)
	case ledger.RuntimeTurnBound:
		if r.cfg.Format == Plain && r.finalPrinted[ids.turn] {
			return
		}
		r.track(ids, e.Sequence)
		m.sequence("admission", uint64(v.AdmissionSequence))
		if r.cfg.Format == Plain {
			if t := r.turns[ids.turn]; t != nil {
				t.display.incomplete = r.epoch > 1 && e.Sequence <= uint64(r.connection.ThroughSeq)
				t.display.resume()
			}
			if change, ok := r.listStarts[ids.agent]; ok && change.TurnID == ids.turn {
				delete(r.listStarts, ids.agent)
				r.report(m, fmt.Sprintf("%s started a turn on %s (turn %d of %d).", r.agentName(ids.agent), r.title(ids), change.TurnsStarted, change.Limits.MaxTurns))
			} else {
				r.report(m, turnStarted)
			}
			return
		}
		r.logMessage(m, ids, "event", e.Type+" "+e.TurnID.String())
	case ledger.RuntimeToolStarted:
		if t := r.turns[ids.turn]; t != nil && t.ids == ids {
			if r.cfg.Format == Plain {
				r.speak(t, true)
			}
			t.display.speech = 0
			if r.cfg.Format == Plain || onlineAction(v.Operation) {
				if t.display.tools == nil {
					t.display.tools = make(map[uuid.UUID]displayTool)
				}
				t.display.tools[v.ToolID] = displayTool{start: v, webSite: e.WebSite}
			}
		}
		if r.cfg.Format == Plain {
			return
		}
		r.logMessage(toolMessage(m, v, v.ToolID), ids, "event", e.Type+" "+v.ToolName+" "+v.Operation)
	case ledger.RuntimeToolResult:
		if r.cfg.Format == Plain {
			r.toolResult(m, v)
			return
		}
		text := e.Type + " " + v.Outcome + " tool=" + v.ToolID.String()
		if v.Outcome != "ok" {
			text += fmt.Sprintf(" /cause {\"tool\":%q}", v.ToolID.String())
		}
		r.logMessage(toolMessage(m, ledger.RuntimeToolStarted{}, v.ToolID), ids, "event", text)
	case ledger.ObjectRef:
		if r.cfg.Format == Log {
			r.logMessage(message{ids: ids, record: e.Sequence}, ids, "event", fmt.Sprintf("%s %d bytes", e.Type, v.Bytes))
		}
	case ledger.RuntimePaidResult:
		if r.cfg.Format == Plain {
			r.paid(m, v)
			return
		}
		text := e.Type + " " + v.Kind
		if v.CostMicros != nil {
			text += fmt.Sprintf(" cost_micros=%d", *v.CostMicros)
		}
		m.subject = launcher.InspectCause{Kind: "paid", ID: v.AttemptID}
		m.id("paid", v.AttemptID)
		r.logMessage(m, ids, "event", text)
	case ledger.RuntimeTurnResult:
		r.rememberEnding(ids, e.Sequence)
		if kept := r.kept[ids.agent]; kept != nil && !kept.sending {
			kept.ended[ids.turn] = true
			if kept.wait == ids.turn {
				r.sendKept(kept)
			}
		}
		if r.cfg.Format == Log {
			r.logMessage(m, ids, "event", fmt.Sprintf("%s outcome=%s reason=%s model_calls=%d tool_dispatches=%d", e.Type, v.Outcome, v.Reason, v.ModelCalls, v.ToolDispatches))
		}
		t := r.turns[ids.turn]
		if t == nil && r.finalPrinted[ids.turn] {
			return
		}
		if t == nil {
			t = &turnState{ids: ids, liveDone: true}
			t.display.incomplete = true
			r.turns[ids.turn] = t
		}
		r.finishTurn(t, v, e.Sequence)
	default:
		if r.cfg.Format == Plain {
			r.report(m, fmt.Sprintf("This build can't show a work update; its effect is unknown here. See /timeline @%d before sending that work again.", r.messages.count+1))
			return
		}
		r.logMessage(m, ids, "event", e.Type)
	}
}

func (r *runner) queueOutage(event session.Event, outage uuid.UUID) {
	a := r.connection.Agents[0]
	ids := lineIDs{agent: a.AgentID, context: a.Contexts[0].ContextID}
	r.pending = append(r.pending, job{ids: ids, notice: event, command: session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: ids.context, Operation: "service.outages", Arguments: session.ServiceOutages{OutageID: outage}}})
}

// track attaches live text once per turn; the turn keeps its bound IDs.
func (r *runner) track(ids lineIDs, bound uint64) {
	r.origins[ids.turn] = ids
	if r.agents[ids.agent] == nil || r.owners[ids.context] != ids.agent {
		return
	}
	if r.turns[ids.turn] != nil {
		return
	}
	t := &turnState{ids: ids, bound: bound}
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
		if r.cfg.Format == Plain {
			r.report(turnMessage(ids), plainCause("live_reset", "", 0, true))
			t.display.speech = 0
		} else {
			cause := HostCauseFor("live_reset")
			r.say(ids, "live_reset:", cause.Cause+"; next: "+cause.Next)
		}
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
	if r.cfg.Format == Plain {
		r.speak(t, false)
		return
	}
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
		r.logSpeech(t, t.live[:end])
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
	if r.cfg.Format == Plain {
		r.speak(t, true)
	} else if len(t.live) > 0 {
		r.logSpeech(t, t.live)
		t.live = nil
	}
	var checks *session.ChecksError
	if errors.As(err, &checks) {
		r.checks(message{ids: ids}, "", session.ChecksNotice{Cause: checks.Cause})
	} else if err != nil && !errors.Is(err, session.ErrFinished) && !errors.Is(err, session.ErrClosed) {
		if r.cfg.Format == Plain {
			m := turnMessage(ids)
			code := r.code(err)
			text := "Live text stopped before an answer was confirmed."
			if code != "" {
				text += " " + r.advice(&m, code)
			}
			r.report(m, text+fmt.Sprintf(" See /status @%d.", r.messages.count+1))
		} else {
			r.say(ids, "live (provisional)", "stopped: "+r.describe(err))
		}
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
		if r.cfg.Format == Plain {
			r.ending(t)
		} else {
			r.say(t.ids, "final (durable)", "none: the turn ended "+t.outcome)
		}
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
			if r.cfg.Format == Plain {
				r.finalRead(t, text, err)
			} else if err != nil {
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
	if r.paused && !r.activeSelected() {
		r.paused = false
		select {
		case r.resume <- struct{}{}:
		default:
		}
	}
}
