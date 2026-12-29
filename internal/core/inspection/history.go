package inspection

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

func recentConsumption() ledger.Consumption {
	c := timelineConsumption()
	for _, kind := range []string{
		ledger.TypeCommand, ledger.TypeBodyPin, ledger.TypeBodyUnpin, ledger.TypeBodiesCollected,
		ledger.TypeLauncherCommandBound, ledger.TypeLauncherCommandReceipt, ledger.TypeRuntimeAgentRegistered, ledger.TypePrivateRevision,
		ledger.TypeRuntimeScopedReceipt, ledger.TypeRuntimeLoopReceipt, ledger.TypeRuntimeContinuationReceipt, ledger.TypeRuntimePaidReceipt,
		ledger.TypeRuntimeEligibilityReceipt, ledger.TypeRuntimeServiceReceipt, ledger.TypeRuntimeRegistrationReceipt, ledger.TypeRuntimeReviewReceipt,
		ledger.TypeRuntimeSetupApplied, ledger.TypeRuntimeSetupReceipt, ledger.TypeValidationReceipt, ledger.TypeValidationMidTurnReceipt,
		ledger.TypeRuntimeToolRightsReceipt, ledger.TypeRuntimeTaskChanged, ledger.TypeRuntimeTaskListChanged, ledger.TypeRuntimeCapacityConfigured, ledger.TypeRuntimeLocalUsed,
		ledger.TypeRuntimePaidRouteConfigured, ledger.TypeRuntimePaidReserved, ledger.TypeRuntimePaidDispatchIntent, ledger.TypeRuntimePaidResult,
		ledger.TypeRuntimeCredentialChanged, ledger.TypeRuntimeSpendConfigured, ledger.TypeRuntimePaidOverrunAcknowledged,
		ledger.TypeRuntimeReviewRequested, ledger.TypeRuntimeReviewResult,
		ledger.TypeRuntimeCommandReturning, ledger.TypeRuntimeCommandEnded, ledger.TypeRuntimeFolderChangeIntended, ledger.TypeRuntimeFolderChangeResult,
		ledger.TypeRuntimeOnlineServiceChanged, ledger.TypeRuntimeOnlineActionRequested, ledger.TypeRuntimeOnlineActionEnded,
		ledger.TypeRuntimeEligibilityChanged, ledger.TypeRuntimeServiceObserved, ledger.TypeRuntimeServiceCauseChanged, ledger.TypeRuntimeServiceAgentChanged, ledger.TypeRuntimeServiceOutageNotice,
		ledger.TypeRuntimeResourceRegistered, ledger.TypeRuntimeWorkDomainRegistered, ledger.TypeRuntimeDeclarationChanged,
		ledger.TypeGraphAnalysisStarted, ledger.TypeGraphAnalysisProgress, ledger.TypeGraphDeltaChunk, ledger.TypeGraphVersionCommitted,
	} {
		c[kind] = []int{1}
	}
	for _, kind := range []string{ledger.TypeRuntimeCommandReceipt, ledger.TypeRuntimeGrantIssued, ledger.TypeRuntimeGrantRevoked} {
		c[kind] = []int{1, 2}
	}
	return c
}

type registration struct {
	session uuid.UUID
	name    string
}

type credentialSource struct {
	kind, locator string
	version       uuid.UUID
}

type title struct {
	agent    uuid.UUID
	text     string
	revision int64
}

type history struct {
	agents  map[uuid.UUID]registration
	titles  map[uuid.UUID]title
	labels  map[uuid.UUID]string
	grants  map[uuid.UUID]ledger.Binding
	sources map[uuid.UUID]credentialSource // last bound, by credential scope
	calls   map[uuid.UUID]*openCall
	effects map[int64]launcher.TimelineRow
	paid    map[uuid.UUID]*payment
	routes  map[uuid.UUID]route
	causes  map[uuid.UUID]serviceCause
	members map[[2]uuid.UUID]int64 // agent and cause, across outage generations
}

func newHistory() history {
	return history{agents: make(map[uuid.UUID]registration), titles: make(map[uuid.UUID]title), labels: make(map[uuid.UUID]string),
		grants: make(map[uuid.UUID]ledger.Binding), sources: make(map[uuid.UUID]credentialSource),
		calls: make(map[uuid.UUID]*openCall), effects: make(map[int64]launcher.TimelineRow), paid: make(map[uuid.UUID]*payment),
		routes: make(map[uuid.UUID]route), causes: make(map[uuid.UUID]serviceCause), members: make(map[[2]uuid.UUID]int64)}
}

func (h *history) size() int {
	return len(h.agents) + len(h.titles) + len(h.labels) + len(h.grants) + len(h.sources) + len(h.calls) + len(h.effects) + len(h.paid) +
		len(h.routes) + len(h.causes) + len(h.members)
}

func (h *history) checkOrigin(r launcher.TimelineRow) error {
	if a, ok := h.agents[r.AgentID]; ok && r.SessionID != (uuid.UUID{}) && r.SessionID != a.session {
		return fail("inspection_inconsistent")
	}
	if v, ok := h.titles[r.ContextID]; ok && r.AgentID != (uuid.UUID{}) && v.agent != r.AgentID {
		return fail("inspection_inconsistent")
	}
	return nil
}

func (h *history) identity(r launcher.TimelineRow) *launcher.TimelineIdentity {
	if r.AgentID == (uuid.UUID{}) {
		return nil
	}
	id := launcher.TimelineIdentity{AgentName: h.agents[r.AgentID].name}
	if t, ok := h.titles[r.ContextID]; ok && t.agent == r.AgentID && t.text != "" {
		id.ContextTitle = t.text
		// The live catalogue numbers duplicate titles in context-ID order.
		// Freeze the number now, not when this page is eventually returned.
		for other, v := range h.titles {
			if other != r.ContextID && v.text == t.text && v.agent == t.agent {
				if id.Ordinal == 0 {
					id.Ordinal = 1
				}
				if bytes.Compare(other[:], r.ContextID[:]) < 0 {
					id.Ordinal++
				}
			}
		}
	}
	if id.AgentName == "" && id.ContextTitle == "" {
		return nil
	}
	return &id
}

func (q *Query) historicalRows(ctx context.Context, record ledger.Record, rows []launcher.TimelineRow) ([]launcher.TimelineRow, bool, error) {
	r, s := &rows[0], q.recent
	var parts []launcher.TimelineRow
	var count bool
	var err error
	if s.owner != nil {
		switch record.Type {
		case ledger.TypeRuntimeToolStarted, ledger.TypeRuntimeToolResult, ledger.TypeRuntimeTurnResult, ledger.TypeRuntimeTurnBound,
			ledger.TypeRuntimePaidReceipt, ledger.TypeRuntimeServiceReceipt, ledger.TypeValidationMidTurnReceipt:
			if err := s.owner.TimelineEffect(q.commit, q.index-1); err != nil {
				return nil, false, fail("inspection_inconsistent")
			}
		}
	}
	switch record.Type {
	case ledger.TypeCommand, ledger.TypeBodyPin, ledger.TypeBodyUnpin, ledger.TypeBodiesCollected,
		ledger.TypePrivateRevision, ledger.TypePrivateScopedRevision, ledger.TypePrivateTurnRevision, ledger.TypeRuntimeContextCreated,
		ledger.TypeRuntimeCapacityConfigured, ledger.TypeRuntimeLocalUsed, ledger.TypeRuntimeWorkAdmitted, ledger.TypeRuntimeWorkDispatched,
		ledger.TypeRuntimeResourceRegistered, ledger.TypeRuntimeWorkDomainRegistered, ledger.TypeRuntimeDeclarationChanged,
		ledger.TypeCaptureInputsPinned, ledger.TypeScratchCreated, ledger.TypeValidationCheckDefined,
		ledger.TypeGraphAnalysisStarted, ledger.TypeGraphAnalysisProgress, ledger.TypeGraphDeltaChunk, ledger.TypeGraphVersionCommitted:
		count = true
	case ledger.TypeRuntimeAgentRegistered:
		p, e := ledger.DecodeRuntimeAgentRegistered(record.Payload)
		if e != nil {
			return nil, false, e
		}
		if _, ok := s.agents[r.AgentID]; ok || r.AgentID == (uuid.UUID{}) || r.SessionID == (uuid.UUID{}) || r.ContextID != p.GeneralContextID {
			return nil, false, fail("inspection_inconsistent")
		}
		if q.guard(record.Payload) != "" {
			p.Directory = ""
		}
		s.agents[r.AgentID] = registration{r.SessionID, p.Directory}
		count = true
	case ledger.TypeRuntimeSetupApplied:
		if s.owner == nil {
			r.Join = "setup"
			break
		}
		target, text, revision, e := s.owner.TimelineSetup(q.commit, q.index-1)
		if e != nil {
			return nil, false, e
		}
		if target.Kind == "context" {
			old := s.titles[target.ID]
			if old.revision+1 != revision || old.revision != 0 && old.agent != target.AgentID {
				return nil, false, fail("inspection_inconsistent")
			}
			r.AgentID, r.ContextID = target.AgentID, target.ID
			if q.guard(record.Payload) != "" {
				text = ""
			}
			s.titles[target.ID] = title{target.AgentID, text, revision}
		}
		count = true
	case ledger.TypeLauncherCommandBound:
		p, e := ledger.DecodeLauncherCommandBound(record.Payload)
		if e != nil {
			return nil, false, e
		}
		err = inherit(r, launcher.TimelineRow{AgentID: p.Origin.AgentID, SessionID: p.Origin.SessionID, ContextID: p.Origin.ContextID, TurnID: p.TurnID})
		r.RequestID, r.Operation, r.Status = p.RequestID, p.Operation, "recorded"
	case ledger.TypeRuntimeGrantIssued, ledger.TypeRuntimeGrantRevoked, ledger.TypeRuntimeToolRightsReceipt:
		if record.TypeVersion == 1 && record.Type != ledger.TypeRuntimeToolRightsReceipt {
			err = q.oldGrant(record, r)
			break
		}
		if s.owner == nil {
			r.Join = "right"
			break
		}
		if len(q.commit.Records) != 3 {
			return nil, false, fail("inspection_inconsistent")
		}
		guard := q.guard(q.commit.Records[2].Payload)
		right, scope, e := s.owner.TimelineRight(q.commit, q.index-1)
		if errors.Is(e, ledger.ErrUnsupportedToolRights) {
			// No authority conclusion, even if a companion says applied.
			r.Facts = &launcher.TimelineFacts{Notice: "unsupported"}
			break
		}
		if e != nil {
			return nil, false, fail("inspection_inconsistent")
		}
		if record.Type == ledger.TypeRuntimeToolRightsReceipt {
			count = true
			break
		}
		if guard != "" {
			r.Withheld = guard
			break
		}
		if right.Label == "" {
			right.Label = s.labels[scope]
		} else if scope != (uuid.UUID{}) {
			// Commands in a given folder use its ID as the workspace.
			// Remember only the guarded name available at this grant.
			s.labels[scope] = right.Label
		}
		r.Status = right.Action
		r.Facts = &launcher.TimelineFacts{Right: &right}
	case ledger.TypeRuntimeReviewRequested:
		_, err = ledger.DecodeRuntimeReviewRequested(record.Payload)
	case ledger.TypeRuntimeReviewResult:
		p, e := ledger.DecodeRuntimeReviewResult(record.Payload)
		r.Status, err = p.Verdict, e
	case ledger.TypeRuntimeTaskChanged:
		p, e := ledger.DecodeRuntimeTaskChanged(record.Payload)
		err = e
		r.Operation, r.Status, r.Reason = p.Action, p.State, p.FailureCause
		if r.Reason == "" {
			r.Reason = p.WaitReason
		}
	case ledger.TypeRuntimeTaskListChanged:
		p, e := ledger.DecodeRuntimeTaskListChanged(record.Payload)
		err = e
		r.Operation, r.Status, r.Reason = p.Action, p.State, p.Reason
		if p.Cause != "" {
			r.Reason = p.Cause
		}
	case ledger.TypeRuntimeEligibilityChanged:
		p, e := ledger.DecodeRuntimeEligibilityChanged(record.Payload)
		err = e
		r.Status, r.Reason = p.State, p.Reason
		if p.FirstAction != nil && p.FirstAction.Refusal != nil {
			refusal := *r
			refusal.TurnID, refusal.Reason = p.FirstAction.Refusal.TurnID, p.FirstAction.Refusal.Code
			refusal.Facts = &launcher.TimelineFacts{Notice: "refused"}
			parts = append(parts, refusal)
		}
	case ledger.TypeRuntimeWorkEnded:
		count = slices.Contains([]string{"released", "succeeded", "released_unsent"}, r.Status)
		if r.WorkID == r.TurnID && (r.Status == "interrupted" || r.Status == "cancelled") {
			parts = q.cutoff(*r)
		}
	case ledger.TypeRuntimeTurnBound:
		// Its own event, unlike the native slot admission.
	case ledger.TypeRuntimeTurnResult:
		p, e := ledger.DecodeRuntimeTurnResult(record.Payload)
		if e != nil {
			return nil, false, e
		}
		if p.Outcome != "finished" {
			parts = q.cutoff(*r)
		}
		if r.Join == "" {
			if p.Outcome == "finished" && p.FinalMessageObject != nil {
				answer := *r
				answer.Facts = &launcher.TimelineFacts{Notice: "answer"}
				parts = append(parts, answer)
			}
			r.Facts = &launcher.TimelineFacts{ModelCalls: &p.ModelCalls}
		}
	case ledger.TypeRuntimeContinuationChanged:
		// A stopped turn carries its reason through the later steps. The stop
		// itself and the ending report it.
		count = slices.Contains([]string{"ready", "model_pending", "tool_pending", "finishing", "reconciling"}, r.Status) ||
			r.Status == "terminal" && (r.Reason == "" || r.Reason == "none")
	case ledger.TypeRuntimeToolStarted, ledger.TypeRuntimeToolResult, ledger.TypeRuntimeCommandRequested, ledger.TypeRuntimeCommandReturning,
		ledger.TypeRuntimeCommandEnded, ledger.TypeRuntimeFolderChangeIntended, ledger.TypeRuntimeFolderChangeResult,
		ledger.TypeRuntimeOnlineServiceChanged, ledger.TypeRuntimeOnlineActionRequested, ledger.TypeRuntimeOnlineActionEnded:
		count, err = q.toolRows(ctx, record, r)
	case ledger.TypeRuntimeCredentialChanged:
		p, e := ledger.DecodeRuntimeCredentialChanged(record.Payload)
		r.Status, err = p.Action, e
		// Each host start binds its configured source again and retires the
		// version it bound last. Only another source, or giving one up, is a
		// change the owner made.
		if p.Action == "bind" {
			last := s.sources[p.ScopeID]
			count = last.kind == p.SourceKind && last.locator == p.SourceLocator &&
				(p.RevokePreviousVersion == (uuid.UUID{}) || p.RevokePreviousVersion == last.version)
			s.sources[p.ScopeID] = credentialSource{p.SourceKind, p.SourceLocator, p.CredentialVersion}
		} else {
			delete(s.sources, p.ScopeID)
		}
	case ledger.TypeRuntimeSpendConfigured:
		_, err = ledger.DecodeRuntimeSpendConfigured(record.Payload)
	case ledger.TypeRuntimePaidOverrunAcknowledged:
		_, err = ledger.DecodeRuntimePaidOverrunAcknowledged(record.Payload)
	case ledger.TypeRuntimePaidRouteConfigured, ledger.TypeRuntimePaidReserved, ledger.TypeRuntimePaidDispatchIntent, ledger.TypeRuntimePaidResult:
		count, err = q.moneyRow(record, r)
	case ledger.TypeRuntimeServiceObserved, ledger.TypeRuntimeServiceCauseChanged, ledger.TypeRuntimeServiceAgentChanged, ledger.TypeRuntimeServiceOutageNotice:
		count, err = q.serviceRow(record, r)
	case ledger.TypeWorkspaceRegistered:
		p, e := ledger.DecodeWorkspaceRegistered(record.Payload)
		if e != nil {
			return nil, false, e
		}
		if q.guard(record.Payload) == "" {
			common := strings.TrimSuffix(strings.ReplaceAll(p.CommonDir, "\\", "/"), "/.git")
			label := common[strings.LastIndexByte(common, '/')+1:]
			if len(label) <= 512 && !strings.ContainsAny(label, ":\r\n") {
				s.labels[p.WorkspaceID] = label
			}
		}
		if q.selection.View == "plain" && r.Withheld != "" {
			parts = append(parts, *r)
			r.Withheld = ""
		}
	case ledger.TypeScratchClosed:
		count = r.Reason == "abandoned"
	case ledger.TypeScratchChanged, ledger.TypeScratchMergeBack, ledger.TypePromotionAdmitted, ledger.TypePromotionAccepted, ledger.TypePromotionNoChange,
		ledger.TypeValidationVisibilityChanged, ledger.TypeValidationAttemptFinished, ledger.TypeValidationHookRefused:
	case ledger.TypePromotionFailed:
		if r.Visibility != "sealed" && r.Join == "" {
			p, e := ledger.DecodePromotionFailed(record.Payload)
			err = e
			if p.Outcome == ledger.FailedDependencyFailed {
				if p.FailedRequestID == p.RequestID {
					return nil, false, fail("inspection_inconsistent")
				}
				r.Facts = &launcher.TimelineFacts{FailedRequestID: p.FailedRequestID}
			}
		}
	case ledger.TypePromotionReceipt:
		count = r.Status == "admitted"
	case ledger.TypeGenerationDerived:
		count = r.Status == "clean"
	case ledger.TypeFinalizationIntended:
		count = r.Status == "intended"
	case ledger.TypePolicyActivationRequested, ledger.TypePolicyActivationHoldChanged, ledger.TypePolicyActivationEnded, ledger.TypePolicyActivated:
	case ledger.TypeValidationRequested, ledger.TypeValidationAttemptQueued, ledger.TypeValidationAttemptStarted, ledger.TypeValidationMidTurnRequested,
		ledger.TypeValidationMidTurnCaptured, ledger.TypeValidationMidTurnCheckStarted:
		count = true
	case ledger.TypeValidationRequestChanged:
		count = slices.Contains([]string{"queued", "running", "ready"}, r.Status)
	case ledger.TypeValidationEvidence:
		count = r.Status == "passed"
	case ledger.TypeValidationRequestEnded, ledger.TypeValidationMidTurnCheckFinished, ledger.TypeValidationMidTurnEnded:
		if r.Visibility != "sealed" && r.Join == "" {
			parts, err = q.checkRows(ctx, record, r)
			// The individual results speak for a completed run. A skipped
			// check, resource warning or incomplete end still needs its row.
			if record.Type == ledger.TypeValidationMidTurnEnded && err == nil && r.Status == "finished" && r.Reason == "completed" &&
				len(parts) == 0 && r.Facts != nil && r.Facts.Checks != nil && r.Facts.Checks.ResourceState == "released" &&
				q.disclose(q.plainRow(*r), false).Withheld == "" {
				count, r.Facts = true, nil
				if c := s.calls[r.ToolID]; c != nil && c.Start.Operation == "checks.run" && c.sameOrigin(*r) {
					c.ordinaryEnd = true
				}
			}
		}
	default:
		var receipt bool
		receipt, count, err = q.receipt(record, r)
		if !receipt {
			r.Facts = &launcher.TimelineFacts{Notice: "unsupported"}
		}
	}
	return parts, count, err
}

// A v1 grant can cover several operations. The envelope names the actor,
// not necessarily the recipient. Confirm the binding before using that
// row's historical name; never reassign the event for filtering.
func (q *Query) oldGrant(record ledger.Record, r *launcher.TimelineRow) error {
	var recipient ledger.Binding
	if record.Type == ledger.TypeRuntimeGrantIssued {
		p, err := ledger.DecodeRuntimeGrantIssued(record.Payload)
		if err != nil {
			return err
		}
		r.Status = "issued"
		if q.selection.View == "plain" {
			if _, exists := q.recent.grants[p.GrantID]; exists {
				return fail("inspection_inconsistent")
			}
			if r.Withheld = q.guard(record.Payload); r.Withheld == "" {
				recipient = p.Grantee
			}
			q.recent.grants[p.GrantID] = recipient
		}
	} else {
		p, err := ledger.DecodeRuntimeGrantRevoked(record.Payload)
		if err != nil {
			return err
		}
		r.Status = "revoked"
		if q.selection.View == "plain" {
			r.Withheld = q.guard(record.Payload)
			recipient = q.recent.grants[p.GrantID]
			delete(q.recent.grants, p.GrantID)
		}
	}
	if r.Withheld == "" && recipient.AgentID != (uuid.UUID{}) && r.AgentID == recipient.AgentID && r.ContextID == recipient.ContextID {
		r.Purpose = "grantee"
	}
	return nil
}

func (q *Query) checkRows(ctx context.Context, record ledger.Record, r *launcher.TimelineRow) ([]launcher.TimelineRow, error) {
	var skipped []string
	switch record.Type {
	case ledger.TypeValidationRequestEnded:
		p, err := ledger.DecodeValidationRequestEnded(record.Payload)
		if err != nil {
			return nil, err
		}
		skipped = p.NotLaunchedCheckIDs
	case ledger.TypeValidationMidTurnEnded:
		p, err := ledger.DecodeValidationMidTurnEnded(record.Payload)
		if err != nil {
			return nil, err
		}
		skipped = p.NotRunCheckIDs
	}
	if record.Type != ledger.TypeValidationRequestEnded && q.selection.View == "plain" && q.recent.owner != nil {
		if err := q.recent.owner.TimelineNotice(ctx, q.commit, q.index-1, TimelineEvidence{}, r); err != nil {
			return nil, err
		}
	}
	var parts []launcher.TimelineRow
	for _, name := range skipped {
		part := *r
		part.CheckName, part.Facts = name, &launcher.TimelineFacts{Notice: "not_run"}
		parts = append(parts, part)
	}
	return parts, nil
}

func (q *Query) receipt(record ledger.Record, r *launcher.TimelineRow) (bool, bool, error) {
	var outcome string
	var ok bool
	var err error
	switch record.Type {
	case ledger.TypeLauncherCommandReceipt:
		_, err = ledger.DecodeLauncherCommandReceipt(record.Payload)
		ok = true
	case ledger.TypeRuntimeCommandReceipt:
		if record.TypeVersion == 2 {
			_, err = ledger.DecodeRuntimeCommandReceiptV2(record.Payload)
			ok = true
			break
		}
		p, e := ledger.DecodeRuntimeCommandReceipt(record.Payload)
		outcome, err = p.Outcome, e
		ok = outcome == "applied"
	case ledger.TypeRuntimeScopedReceipt:
		p, e := ledger.DecodeRuntimeScopedReceipt(record.Payload)
		outcome, err = p.Outcome, e
		ok = slices.Contains([]string{"applied", "admitted", "dispatched", "recorded"}, outcome)
		if e == nil {
			err = q.scopedEffect(record, p)
		}
	case ledger.TypeRuntimeLoopReceipt:
		p, e := ledger.DecodeRuntimeLoopReceipt(record.Payload)
		outcome, err = p.Outcome, e
		ok = outcome == "applied"
	case ledger.TypeRuntimeContinuationReceipt:
		p, e := ledger.DecodeRuntimeContinuationReceipt(record.Payload)
		outcome, err = p.Outcome, e
		ok = outcome == "recorded"
	case ledger.TypeRuntimeEligibilityReceipt:
		p, e := ledger.DecodeRuntimeEligibilityReceipt(record.Payload)
		outcome, err = p.Outcome, e
		ok = outcome == "recorded"
	case ledger.TypeRuntimeServiceReceipt:
		p, e := ledger.DecodeRuntimeServiceReceipt(record.Payload)
		outcome, err = p.Outcome, e
		ok = outcome == "recorded"
	case ledger.TypeRuntimePaidReceipt:
		p, e := ledger.DecodeRuntimePaidReceipt(record.Payload)
		outcome, err = p.Outcome, e
		ok = slices.Contains([]string{"configured", "bound", "revoked", "delegated", "reserved", "sent", "settled", "no_charge", "released_unsent", "corrected", "acknowledged"}, outcome)
		r.AttemptID = p.AttemptID
	case ledger.TypeRuntimeRegistrationReceipt:
		p, e := ledger.DecodeRuntimeRegistrationReceipt(record.Payload)
		outcome, err = p.Outcome, e
		ok = outcome == "applied"
	case ledger.TypeRuntimeReviewReceipt:
		p, e := ledger.DecodeRuntimeReviewReceipt(record.Payload)
		outcome, err = p.Outcome, e
		ok = outcome == "approved" || outcome == "requested"
	case ledger.TypeRuntimeSetupReceipt:
		if q.recent.owner == nil {
			r.Join = "setup"
			break
		}
		_, _, _, err = q.recent.owner.TimelineSetup(q.commit, q.index-1)
		ok = true
	case ledger.TypeValidationReceipt:
		_, err = ledger.DecodeValidationReceipt(record.Payload)
		ok = true
	case ledger.TypeValidationMidTurnReceipt:
		p, e := ledger.DecodeValidationMidTurnReceipt(record.Payload)
		outcome, err = p.Outcome, e
		ok = outcome == "recorded"
		if e == nil && p.Submission.Operation == "checks.end" {
			if call := q.recent.byEffect(p.RunID); call != nil {
				if call.Start.Operation != "checks.run" || !call.sameOrigin(*r) || call.receipt != 0 || p.EffectSequence < int64(q.commit.First) || p.EffectSequence >= r.Sequence || q.commit.Records[p.EffectSequence-int64(q.commit.First)].Type != ledger.TypeValidationMidTurnEnded {
					return true, false, fail("inspection_inconsistent")
				}
				call.receipt = r.Sequence
			}
		}
	default:
		return false, false, nil
	}
	r.Status = outcome
	if !ok && r.Join == "" && outcome != "unknown" {
		notice := "unsupported"
		if slices.Contains([]string{"refused", "denied", "rejected", "failed"}, outcome) || strings.HasSuffix(outcome, "_denied") {
			notice = "refused"
		}
		r.Facts = &launcher.TimelineFacts{Notice: notice}
	}
	return true, ok, err
}
