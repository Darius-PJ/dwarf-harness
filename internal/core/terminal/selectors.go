package terminal

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

type titleKey struct {
	agent uuid.UUID
	title string
}

// Assign duplicate numbers in context-ID order, without changing the initial
// selection. A reconnect never reuses the number of a disabled context.
func (r *runner) indexTitles(a *Agent) {
	if r.titleRanks == nil {
		r.titleRanks = make(map[titleKey]map[uuid.UUID]int)
	}
	contexts := slices.Clone(a.Contexts)
	slices.SortFunc(contexts, func(a, b Context) int { return bytes.Compare(a.ContextID[:], b.ContextID[:]) })
	for _, c := range contexts {
		key := titleKey{a.AgentID, c.Title}
		ranks := r.titleRanks[key]
		if ranks == nil {
			ranks = make(map[uuid.UUID]int)
			r.titleRanks[key] = ranks
		}
		if ranks[c.ContextID] == 0 {
			ranks[c.ContextID] = len(ranks) + 1
		}
	}
}

func (r *runner) displayTitle(ids lineIDs) string {
	title := r.titles[ids.context]
	ranks := r.titleRanks[titleKey{ids.agent, title}]
	if len(ranks) > 1 {
		return fmt.Sprintf("%s (%d)", title, ranks[ids.context])
	}
	return title
}

// Matches are entities, not spellings: an ID and a name for the same thing
// count once. Choices are always enabled contexts, even for an agent lookup.
type selectorResult struct {
	token     string
	matches   []lineIDs
	choices   []lineIDs
	malformed bool
}

func (r *runner) resolveAgent(token string) selectorResult {
	result := selectorResult{token: token}
	var all []lineIDs
	for _, a := range r.connection.Agents {
		match := token != "" && (strings.EqualFold(a.Name, token) || a.AgentID.String() == token)
		if match {
			result.matches = append(result.matches, lineIDs{agent: a.AgentID})
		}
		for _, c := range a.Contexts {
			ids := lineIDs{agent: a.AgentID, context: c.ContextID}
			all = append(all, ids)
			if match {
				result.choices = append(result.choices, ids)
			}
		}
	}
	if len(result.matches) == 0 {
		result.choices = all
	}
	return result
}

func (r *runner) resolveService(fields []string) selectorResult {
	if len(fields) != 1 {
		return selectorResult{malformed: true}
	}
	token := fields[0]
	result := r.resolveAgent(token)
	if id, ok := parseID(token); ok {
		// Service status by full ID also works outside the enabled set.
		if r.agents[id] == nil {
			result.matches = append(result.matches, lineIDs{agent: id})
		}
	}
	return result
}

func (r *runner) resolveContext(command, rest string, fields []string) selectorResult {
	agent, title, slash := strings.Cut(strings.TrimLeftFunc(rest, unicode.IsSpace), "/")
	if !slash {
		a, okAgent := parseFieldID(fields, 0, 2)
		c, okContext := parseFieldID(fields, 1, 2)
		if command != "/context" || !okAgent || !okContext || r.owners[c] != a {
			// A bare agent is not a context, even if it has only one title.
			choices := r.resolveAgent(strings.TrimSpace(rest)).choices
			return selectorResult{malformed: true, choices: choices}
		}
		agent, title = fields[0], fields[1]
	}
	result := r.resolveAgent(agent)
	if agent == "" || title == "" || strings.IndexFunc(agent, unicode.IsSpace) >= 0 {
		return selectorResult{malformed: true, choices: result.choices}
	}
	if len(result.matches) != 1 {
		return result
	}
	result.token = agent + "/" + title
	result.matches = nil
	for _, ids := range result.choices {
		if title == r.titles[ids.context] || title == r.displayTitle(ids) || title == ids.context.String() {
			result.matches = append(result.matches, ids)
		}
	}
	if len(result.matches) > 1 {
		result.choices = result.matches
	}
	return result
}

func (r *runner) selection(command string, result selectorResult) (lineIDs, bool) {
	if r.cfg.Format == Plain && (result.malformed || len(result.matches) != 1) {
		if result.malformed && command != "/context" && command != "/service" && len(result.choices) == 0 {
			r.window("That turn selection isn't valid; nothing was sent. Use /help for accepted forms.")
			return lineIDs{}, false
		}
		kind := "context"
		if command == "/service" || !result.malformed && !strings.Contains(result.token, "/") {
			kind = "agent"
		}
		chosen := `"` + strings.ReplaceAll(escape(result.token), `"`, `\"`) + `"`
		for _, part := range strings.Split(result.token, "/") {
			if _, id := parseID(part); id {
				chosen = "that ID"
			}
		}
		text := "No " + kind + " is called " + chosen
		switch {
		case result.malformed:
			text = "That " + kind + " selection isn't valid"
		case len(result.matches) == 2:
			text = "Two " + kind + "s fit " + chosen
		case len(result.matches) > 2:
			text = fmt.Sprintf("%d %ss fit %s", len(result.matches), kind, chosen)
		}
		r.window(text + "; nothing was sent. Choose:")
		if command == "/service" {
			for _, a := range r.connection.Agents {
				ids := lineIDs{agent: a.AgentID}
				if len(result.matches) > 0 && !slices.Contains(result.matches, ids) {
					continue
				}
				m := message{ids: ids}
				command := r.serviceCommand(&m)
				r.report(m, command)
			}
		} else {
			r.choices(result.choices)
		}
		return lineIDs{}, false
	}
	if result.malformed {
		text := command + " needs one turn UUID"
		switch command {
		case "/context":
			text = "/context needs an enabled agent UUID and one of its context UUIDs"
		case "/service":
			text = "/service needs at most one agent UUID"
		}
		r.say(lineIDs{}, "refused:", text)
		return lineIDs{}, false
	}
	if len(result.matches) == 1 {
		return result.matches[0], true
	}
	reason := " no matching name"
	if len(result.matches) > 1 {
		reason = " ambiguous name"
	}
	r.say(lineIDs{}, "refused:", command+reason)
	for _, ids := range result.choices {
		r.say(ids, "choice", r.agents[ids.agent].Name+"/"+r.displayTitle(ids))
	}
	return lineIDs{}, false
}

// Settled turns leave the live-text map. Remember the latest ending by
// record order, not by the order in which status replies arrive.
type turnEnding struct {
	turn     uuid.UUID
	sequence uint64
}

func (r *runner) rememberEnding(ids lineIDs, sequence uint64) {
	r.origins[ids.turn] = ids
	if sequence <= r.latest[ids.context].sequence {
		return
	}
	if r.latest == nil {
		r.latest = make(map[uuid.UUID]turnEnding)
	}
	r.latest[ids.context] = turnEnding{ids.turn, sequence}
}

func (r *runner) observeView(ids lineIDs, view session.TurnView) {
	ids.turn = view.TurnID
	if view.Result != nil {
		r.rememberEnding(ids, uint64(view.Result.EndingSequence))
	}
	if t := r.turns[ids.turn]; t != nil && view.State == "recovery_pending" {
		if r.cfg.Format == Plain {
			r.speak(t, true)
			r.flushTools(t)
			if len(t.display.displayed) != 0 {
				r.report(turnMessage(t.ids), "The live text isn't a recorded answer.")
			}
		}
		if n := t.display.command; n != 0 {
			m := turnMessage(ids)
			m.sequence("command", n)
			text := fmt.Sprintf("The record of command @%d couldn't be written. What it changed stays changed", n)
			if !t.display.commandProject {
				text += " (/changes " + r.agentName(ids.agent) + ")"
			}
			text += ". Check the disk, then restart dwarf-harness."
			if r.cfg.Format == Plain {
				r.report(m, text)
			} else {
				r.logMessage(m, ids, "command_recording_failed", text)
			}
		}
		delete(r.turns, ids.turn)
		r.resumeInput()
	}
}

// The same tracked turns govern Ctrl-C and shorthand. A delayed start event
// cannot revive a turn already known to have ended.
func (r *runner) activeTurn(contextID uuid.UUID) (*turnState, bool) {
	var active *turnState
	for _, t := range r.turns {
		if t.ids.context != contextID || t.ended || t.bound != 0 && t.bound <= r.latest[contextID].sequence {
			continue
		}
		if active != nil {
			return nil, false
		}
		active = t
	}
	return active, true
}

func (r *runner) turnCommand(name, rest string, fields []string) {
	ids := r.selected
	turn, explicit := parseFieldID(fields, 0, 1)
	if len(fields) == 1 && strings.HasPrefix(fields[0], "@") && !strings.Contains(fields[0], "/") {
		m, ok := r.reference(fields[0])
		if !ok {
			return
		}
		if m.subject.Kind != "turn" || m.ids.turn == (uuid.UUID{}) {
			r.wrongKind(m, "turn to inspect or cancel")
			return
		}
		ids, explicit = m.ids, true
	} else if explicit {
		if origin, known := r.origins[turn]; known {
			ids = origin
		}
		ids.turn = turn
	} else if len(fields) != 0 {
		var ok bool
		ids, ok = r.selection(name, r.resolveContext(name, rest, fields))
		if !ok {
			return
		}
	}
	if !r.enabled(ids) {
		return
	}
	if !explicit {
		active, consistent := r.activeTurn(ids.context)
		switch {
		case !consistent:
			if r.cfg.Format == Plain {
				r.report(message{ids: ids}, "This window can't identify the current turn; no stop was sent. Type /reconnect.")
				return
			}
			r.say(ids, "refused:", name+" multiple running turns observed; use a turn UUID")
			return
		case active != nil:
			ids.turn = active.ids.turn
		case name == "/cancel":
			next := "/status"
			if len(fields) != 0 {
				next += " " + strings.TrimLeftFunc(rest, unicode.IsSpace)
			}
			if r.cfg.Format == Plain {
				suggestion := "/status"
				if token := r.choice(ids); token != "" {
					suggestion += " " + token
				} else {
					suggestion = fmt.Sprintf("/context @%d, then /status", r.messages.count+1)
				}
				r.report(message{ids: ids}, "No running turn to cancel; nothing was sent. Type "+suggestion+".")
				return
			}
			r.say(ids, "refused:", "/cancel no running turn observed; next: "+next)
			return
		default:
			ids.turn = r.latest[ids.context].turn
		}
	}
	if name == "/cancel" {
		r.prepare(ids, session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: ids.context, Operation: "turn.cancel", Arguments: session.TurnCancel{TurnID: ids.turn}})
		return
	}
	command := session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: ids.context, Operation: "turn.status", Arguments: session.TurnStatus{TurnID: ids.turn}}
	r.pending = append(r.pending, job{ids: ids, final: name == "/final", refreshTurn: ids.turn == (uuid.UUID{}), command: command})
}

// With no target at acceptance, the worker may discover one, not act on it.
// Report that snapshot's subject, not a turn from a later event or selection.
func (r *runner) refreshedTurn(j job, snapshot session.Snapshot) {
	for _, row := range snapshot.Contexts {
		if row.AgentID != j.ids.agent || row.ContextID != j.ids.context {
			continue
		}
		ids := j.ids
		var pending session.TurnView
		for _, v := range row.View.Turns {
			if v.State == "recovery_pending" {
				if v.BoundSequence > pending.BoundSequence {
					pending = v
				}
				continue
			}
			if ids.turn != (uuid.UUID{}) {
				if r.cfg.Format == Plain {
					r.report(message{ids: j.ids}, "This window can't identify the current turn. Type /reconnect.")
					return
				}
				r.say(ids, "refused:", "multiple running turns observed; use a turn UUID")
				return
			}
			ids.turn = v.TurnID
		}
		if last := row.LastTurn; last != nil {
			r.rememberEnding(lineIDs{agent: ids.agent, context: ids.context, turn: last.TurnID}, last.Sequence)
			if ids.turn == (uuid.UUID{}) {
				ids.turn = last.TurnID
			}
		}
		state := ""
		if ids.turn == (uuid.UUID{}) {
			if pending.TurnID == (uuid.UUID{}) {
				if r.cfg.Format == Plain {
					r.report(message{ids: ids, record: snapshot.ThroughSequence}, "No turn is visible to this window in this context.")
					return
				}
				r.say(ids, "status", "no turn observed")
				return
			}
			ids.turn, state = pending.TurnID, "recovery pending; "
		}
		r.origins[ids.turn] = ids
		next := "/status"
		if j.final {
			next = "/final"
		}
		if r.cfg.Format == Plain {
			m := turnMessage(ids)
			m.record = snapshot.ThroughSequence
			text := "This context has a turn."
			if state != "" {
				text = "This turn was cut off and can't resume; recovery isn't finished."
			}
			r.report(m, fmt.Sprintf("%s Type %s @%d.", text, next, r.messages.count+1))
			return
		}
		r.say(ids, "status", fmt.Sprintf("%sturn=%s; next: %s %s", state, ids.turn, next, ids.turn))
		return
	}
	r.cause(j.ids, "selection_unavailable", "")
}
