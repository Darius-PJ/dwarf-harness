package terminal

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

type landAction uint8

const (
	landRequest landAction = iota + 1
	landCancel
)

type landPhase uint8

const (
	landPreparing landPhase = iota
	landQueued
	landSent
	landUnknown
)

// Only the output runner changes an attempt. Keep the original command for
// its coordinates, never to send it a second time.
type landAttempt struct {
	ids        lineIDs
	phase      landPhase
	request    session.Command
	connection uuid.UUID
}

func (r *runner) landCommand(ids lineIDs, n uint64, action landAction) string {
	cmd := "/land"
	if action == landCancel {
		cmd += " cancel"
	}
	ids.turn = uuid.UUID{}
	if choice := r.choice(ids); choice != "" {
		return cmd + " " + choice
	}
	return fmt.Sprintf("/context @%d, then %s", n, cmd)
}

func (r *runner) landNotice(m message, kind, text string) {
	if r.cfg.Format == Log {
		r.logMessage(m, m.ids, kind, text)
	} else {
		r.report(m, text)
	}
}

func (r *runner) landLine(rest string, fields []string) {
	action := landRequest
	if len(fields) != 0 && fields[0] == "cancel" {
		action = landCancel
		rest = strings.TrimPrefix(strings.TrimLeftFunc(rest, unicode.IsSpace), "cancel")
		fields = fields[1:]
	}
	ids := r.selected
	if len(fields) == 1 && action == landCancel && strings.HasPrefix(fields[0], "@") && !strings.Contains(fields[0], "/") {
		m, ok := r.reference(fields[0])
		if !ok {
			return
		}
		if m.subject.Kind != "landing" || m.subject.ID == (uuid.UUID{}) {
			r.wrongKind(m, "landing to cancel")
			return
		}
		ids = lineIDs{agent: m.ids.agent, context: m.ids.context}
		if r.enabled(ids) {
			r.cancelLanding(ids, m.subject.ID, false)
		}
		return
	}
	if len(fields) > 0 {
		selector := r.resolveContext("/land", rest, fields)
		if selector.malformed {
			r.landNotice(message{}, "refused:", "Use /land [Agent/Title] or /land cancel [Agent/Title|@N]; nothing was sent.")
			return
		}
		var ok bool
		ids, ok = r.selection("/land", selector)
		if !ok {
			return
		}
	}
	if !r.enabled(ids) {
		return
	}
	state := r.promotionTracking(ids)
	if a := state.attempt; a != nil {
		if a.phase == landUnknown {
			r.lookupLanding(a)
			return
		}
		if action == landRequest {
			r.landNotice(message{ids: ids}, "refused:", "This window is already asking to land this change; nothing else was requested.")
			return
		}
	}
	if action == landCancel {
		r.queue(ids, landCommandFor(ids, "promotion.status", session.PromotionStatus{})).land = action
		return
	}
	state.attempt = &landAttempt{ids: ids, phase: landPreparing}
	r.queue(ids, landCommandFor(ids, "promotion.prepare", session.PromotionPrepare{})).land = action
}

func landCommandFor(ids lineIDs, op string, args any) session.Command {
	return session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: ids.context, Operation: op, Arguments: args}
}

// The read and its single continuation occupy the typed line's place in
// the queue. Neither a later message nor a reconnect can get between them.
func (r *runner) continueLand(ids lineIDs, action landAction, command session.Command) {
	r.checkSubmission(command.Operation)
	r.pending = slices.Insert(r.pending, 0, job{ids: ids, land: action, command: command})
}

func (r *runner) landPrepared(ids lineIDs, p session.PromotionPrepareResult) {
	state := r.promotionTracking(ids)
	m := message{ids: ids}
	if p.Working {
		r.landNotice(m, "refused:", r.landingAdvice("land_turn_active", r.messages.count+1, m))
	}
	if p.LandingRunning {
		r.landNotice(m, "refused:", "A landing is already running here; nothing new was requested.")
		r.continueLand(ids, landRequest, landCommandFor(ids, "promotion.status", session.PromotionStatus{}))
	}
	switch {
	case p.Working || p.LandingRunning:
	case p.ScratchState == "several":
		r.landNotice(m, "refused:", fmt.Sprintf("This context has working copies in more than one workspace, so /land can't choose; nothing was requested. Use /send; /timeline @%d shows the workspace IDs.", r.messages.count+1))
	case p.Target == nil:
		r.landNotice(m, "refused:", "This context has no working copy to land from; nothing was requested. Ask the agent to make its change first.")
	default:
		command := landCommandFor(ids, "promotion.request", session.PromotionRequest{
			WorkspaceID: p.Target.WorkspaceID, Head: p.Target.Head, RestartFrom: p.Target.RestartFrom, RequireIdle: true,
		})
		command.Expected = &session.ExpectedEntity{Kind: "context", ID: ids.context, Revision: p.ContextRevision}
		state.attempt.phase, state.attempt.request = landQueued, command
		m = job{ids: ids, command: command}.metadata(session.CommandResult{})
		r.landNotice(m, "landing", "Asking to land this change. To cancel: "+r.landCommand(ids, r.messages.count+1, landCancel))
		r.continueLand(ids, landRequest, command)
		return
	}
	state.attempt = nil
}

// An unavailable integration can mean the append itself is uncertain. Only
// a specific pre-admission refusal, never a generic error, releases the slot.
func (r *runner) landRefused(err error) bool {
	if errors.Is(err, session.ErrEligibilityHeld) {
		return true
	}
	code := launcher.Code(r.code(err))
	var typed interface {
		OwnerRefusal() (launcher.Code, launcher.RefusalDetail, string)
	}
	if errors.As(err, &typed) {
		wire, detail, _ := typed.OwnerRefusal()
		code = wire
		if detail.Reason != "" && detail.Reason != "integration_unavailable" && detail.Reason != "request_in_flight" {
			return true
		}
	}
	switch code {
	case launcher.StaleRevision, launcher.CommandMismatch, launcher.InvalidCommand, launcher.NotReady, launcher.Held:
		return true
	}
	return false
}

func (r *runner) dropLand(j job) {
	if j.land == landRequest && j.command.Operation != "promotion.status" {
		state := r.promotions[j.ids.context]
		if a := state.attempt; a != nil && (a.phase == landPreparing || a.phase == landQueued) {
			state.attempt = nil
		}
	}
}

func (r *runner) lostLand(j job) {
	state := r.promotionTracking(j.ids)
	m := j.metadata(session.CommandResult{})
	if j.land == landCancel {
		id := j.command.Arguments.(session.PromotionCancel).RequestID
		m.subject = launcher.InspectCause{Kind: "landing", ID: id}
		// Follow even a numbered landing omitted from the next no-ID read.
		shown := state.shown[id]
		shown.admitted = true
		state.shown[id] = shown
		r.landNotice(m, "refused:", "The connection ended before the cancellation reply, so it is unknown whether it took effect. Type /reconnect to see this landing's state.")
		return
	}
	state.attempt.phase = landUnknown
	r.landNotice(m, "refused:", "The connection ended before the reply, so it is unknown whether this landing request was accepted. Type /reconnect to find out.")
}

func (r *runner) landUnanswered(j job, result session.CommandResult) {
	a := r.promotionTracking(j.ids).attempt
	a.phase = landUnknown
	r.landNotice(j.metadata(result), "refused:", "The host couldn't say whether this landing request was accepted. Type /reconnect to find out.")
	// A named cancellation typed while the request was in flight must
	// now only look. Numbered cancellations already have their own target.
	before := len(r.pending)
	r.pending = slices.DeleteFunc(r.pending, func(p job) bool {
		return p.ids == j.ids && p.land == landCancel && p.command.Operation == "promotion.status"
	})
	if len(r.pending) != before {
		r.lookupLanding(a)
	}
}

func (r *runner) resumeLandings() {
	for _, state := range r.promotions {
		if a := state.attempt; a != nil && a.phase == landUnknown {
			r.lookupLanding(a)
		}
	}
}

func (r *runner) lookupLanding(a *landAttempt) {
	ids := a.ids
	if r.owners[ids.context] != ids.agent {
		r.landNotice(message{ids: ids}, "refused:", "This context isn't enabled in this window, so the earlier landing request can't be checked here.")
		return
	}
	if a.connection == (uuid.UUID{}) {
		r.landNotice(message{ids: ids}, "refused:", "The earlier landing request couldn't be checked, so its outcome is still unknown: the original connection isn't available. Type /reconnect and check /timeline.")
		return
	}
	lookup := func(j job) bool {
		q, ok := j.command.Arguments.(session.PromotionPrepare)
		return ok && q.Attempt != nil && q.Attempt.RequestID == a.request.CommandID
	}
	if r.running != nil && lookup(*r.running) || slices.ContainsFunc(r.pending, lookup) {
		return
	}
	args := session.PromotionPrepare{Attempt: &session.PromotionAttempt{RequestID: a.request.CommandID, ConnectionID: a.connection}}
	r.queue(ids, landCommandFor(ids, "promotion.prepare", args)).land = landRequest
}

func (r *runner) landLookup(ids lineIDs, attempt session.PromotionAttempt, outcome string) {
	state := r.promotionTracking(ids)
	m := job{ids: ids, command: state.attempt.request}.metadata(session.CommandResult{})
	if outcome == "admitted" {
		m.subject = launcher.InspectCause{Kind: "landing", ID: attempt.RequestID}
	}
	if r.cfg.Format == Log {
		r.logMessage(m, ids, "landing", fmt.Sprintf("request=%s admission=%s", attempt.RequestID, outcome))
	} else {
		land := r.landCommand(ids, r.messages.count+1, landRequest)
		switch outcome {
		case "admitted":
			r.report(m, "The earlier landing request was accepted.")
		case "not_admitted":
			r.report(m, "The earlier landing request wasn't accepted, so it changed nothing. To ask again: "+land)
		case "deciding":
			if attempt.ConnectionID == r.connection.ConnectionID {
				land = "/reconnect, then " + land
			}
			r.report(m, "The earlier landing request is still being decided; nothing new was requested. To look again: "+land)
		}
	}
	if outcome == "not_admitted" || outcome == "admitted" {
		state.attempt = nil
	}
	if outcome == "admitted" {
		r.followLanding(ids, attempt.RequestID)
	}
}

func (r *runner) followLanding(ids lineIDs, request uuid.UUID) {
	state := r.promotionTracking(ids)
	if _, known := state.shown[request]; !known {
		state.shown[request] = promotionShown{admitted: true}
	}
	r.continueLand(ids, landRequest, landCommandFor(ids, "promotion.status", session.PromotionStatus{RequestID: request}))
}

func (r *runner) landCandidates(j job, views []session.PromotionView) {
	var live []session.PromotionView
	for _, v := range views {
		if landingPending(v) {
			live = append(live, v)
		}
	}
	m := message{ids: j.ids}
	switch len(live) {
	case 0:
		r.landNotice(m, "landing", "No landing is running here; nothing was cancelled.")
	case 1:
		r.cancelLanding(j.ids, live[0].RequestID, true)
	default:
		r.landNotice(m, "refused:", fmt.Sprintf("%d landings are running here; none was cancelled.", len(live)))
		for _, v := range live {
			r.showPromotion(j, v, true)
			if r.cfg.Format == Log {
				r.logLine(j.ids, "landing", fmt.Sprintf("To cancel this one: /land cancel @%d", r.messages.count))
			}
		}
	}
}

func (r *runner) cancelLanding(ids lineIDs, request uuid.UUID, followup bool) {
	command := landCommandFor(ids, "promotion.cancel", session.PromotionCancel{RequestID: request})
	m := job{ids: ids, command: command}.metadata(session.CommandResult{})
	m.subject = launcher.InspectCause{Kind: "landing", ID: request}
	r.landNotice(m, "landing", "Asking to cancel the landing.")
	if followup {
		r.continueLand(ids, landCancel, command)
	} else {
		r.queue(ids, command).land = landCancel
	}
}
