package workspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger/appender"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
)

// admit shares capture and publication for native and mechanical admissions.
// Its caller owns a service operation; admission owns the reservation on entry.
func (s *Service) admit(ctx context.Context, plan requestPlan, token *reservation) (state RequestState, err error) {
	defer token.release()
	r := plan.request
	if r.Native != nil {
		sub := r.Native.Submission
		if r.Actor != ledger.ActorOwner || r.Native.Preflight == nil || sub.Origin.ContextID != r.ContextID || sub.Arguments.WorkspaceID != r.WorkspaceID || sub.Arguments.Head != r.Head || sub.Arguments.RestartFrom != r.RestartFrom {
			return state, ErrInvalid
		}
		if _, err := sub.Encode(); err != nil {
			return state, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
	}
	s.mu.Lock()
	if err = s.usableLocked(); err != nil {
		s.mu.Unlock()
		return state, err
	}
	if previous, found, identityErr := s.identity(r); found {
		s.mu.Unlock()
		return previous, identityErr
	}
	s.inFlight[r.RequestID] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.inFlight, r.RequestID)
		s.mu.Unlock()
	}()
	sealed, err := s.engine.capture(ctx, s.captureScratch(plan.workspace, plan.scratch), plan.baseline, token, sealCapture)
	if err != nil {
		return state, err
	}
	keepCapture := false
	defer func() {
		if !keepCapture {
			_, _, cleanupErr := s.git.repository(context.WithoutCancel(ctx), s.colony, plan.workspace.CommonDir, nil, []int{0}, "update-ref", "-d", "--end-of-options", sealed.RetentionRef, sealed.Tree)
			if cleanupErr != nil {
				err = errors.Join(err, fmt.Errorf("capture release: %w", cleanupErr))
			}
		}
	}()
	digest, _, err := s.store.PublishBody(ctx, bytes.NewReader(sealed.Manifest))
	if err != nil {
		return state, err
	}
	if digest != ledger.Digest(sealed.ManifestSHA256) {
		return state, fmt.Errorf("%w: published manifest digest differs", ErrInvalid)
	}
	s.mu.Lock()
	lineage := plan.lineage
	if lineage == (uuid.UUID{}) {
		lineage = s.deps.newID()
	}
	pin := s.deps.newID()
	s.mu.Unlock()
	p := ledger.PromotionAdmitted{
		RequestID: r.RequestID, WorkspaceID: r.WorkspaceID, ScratchID: plan.scratch.ID, ContextID: r.ContextID,
		LineageID: lineage, Checkpoint: plan.checkpoint, ParentRequestID: r.Head, RestartFrom: r.RestartFrom,
		ScratchBase: plan.scratch.BaseCommit, BaselineTree: plan.baseline, DeltaBaseTree: plan.baseline,
		CaptureID: sealed.ID, SealedTree: sealed.Tree, ManifestSHA256: digest,
		InputsRevision: int64(sealed.InputsRevision), CaptureInputsSHA256: ledger.Digest(sealed.InputsSHA256), PinID: pin,
	}
	pinPayload, err := (ledger.BodyPin{PinID: pin}).Encode()
	if err != nil {
		return state, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	refs := []ledger.Digest{digest}
	drafts := []ledger.Draft{
		{Type: ledger.TypePromotionAdmitted, TypeVersion: 1, Actor: r.Actor, ContextID: r.ContextID, BodyRefs: refs},
		{Type: ledger.TypeBodyPin, TypeVersion: 1, Actor: r.Actor, ContextID: r.ContextID, BodyRefs: refs, Payload: pinPayload},
	}
	if s.deps.beforeAppend != nil {
		s.deps.beforeAppend()
	}
	if r.Native != nil {
		state, keepCapture, err = s.admitNative(ctx, plan, token, p, drafts)
		return state, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Integration may have failed the local parent during the seal. Return the
	// public head refusal rather than exposing the record rule's ErrInvalid.
	if _, err = s.headPlan(r, s.scratches[plan.scratch.ID]); err != nil {
		return state, err
	}
	p.ScratchObservationID, p.MergeBackIDs = s.admissionProvenance(s.scratches[plan.scratch.ID], r.Head, s.store.Durable()+1)
	payload, err := p.Encode()
	if err != nil {
		return state, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	drafts[0].Payload = payload
	if err = s.appendLocked(ctx, drafts, nil); err != nil {
		keepCapture = errors.Is(err, ErrPoisoned)
		return state, err
	}
	keepCapture = true
	token.keepSlot()
	return s.requests[r.RequestID].state, nil
}

// admitNative never holds a workspace lock across the agents preflight.
// Everything between that callback and SubmitAt is an in-memory plan.
func (s *Service) admitNative(ctx context.Context, plan requestPlan, token *reservation, admitted ledger.PromotionAdmitted, drafts []ledger.Draft) (RequestState, bool, error) {
	r := plan.request
	sub := r.Native.Submission
	raw, err := sub.Encode()
	if err != nil {
		return RequestState{}, false, ErrInvalid
	}
	digest := ledger.Digest(sha256.Sum256(raw))
	commandPayload, err := (ledger.Command{CommandID: r.RequestID, SubmissionSHA256: digest}).Encode()
	if err != nil {
		return RequestState{}, false, err
	}
	command := ledger.Draft{Type: ledger.TypeCommand, TypeVersion: 1, Actor: ledger.ActorOwner, AgentID: sub.Origin.AgentID, ExecutionSessionID: sub.Origin.SessionID, ContextID: sub.Origin.ContextID, OperationID: r.RequestID, Payload: commandPayload}
	for range 3 {
		tail, err := r.Native.Preflight(ctx)
		if err != nil {
			return RequestState{}, false, err
		}
		s.mu.Lock()
		state, keep, err := s.submitAdmissionLocked(ctx, plan, token, admitted, drafts, command, sub, digest, tail)
		s.mu.Unlock()
		if errors.Is(err, ledgerstore.ErrTailMoved) {
			continue
		}
		return state, keep, err
	}
	return RequestState{}, false, &BusyError{Reason: "ledger_tail"}
}

func (s *Service) submitAdmissionLocked(ctx context.Context, plan requestPlan, token *reservation, admitted ledger.PromotionAdmitted, drafts []ledger.Draft, command ledger.Draft, sub ledger.PromotionSubmission, digest ledger.Digest, tail uint64) (RequestState, bool, error) {
	if err := s.usableLocked(); err != nil {
		return RequestState{}, false, err
	}
	if tail > math.MaxInt64-4 {
		return RequestState{}, false, ErrInvalid
	}
	r := plan.request
	if _, err := s.headPlan(r, s.scratches[plan.scratch.ID]); err != nil {
		return RequestState{}, false, err
	}
	admitted.ScratchObservationID, admitted.MergeBackIDs = s.admissionProvenance(s.scratches[plan.scratch.ID], r.Head, tail+2)
	payload, err := admitted.Encode()
	if err != nil {
		return RequestState{}, false, err
	}
	drafts[0].Payload = payload
	receiptPayload, err := (ledger.PromotionReceipt{CommandID: r.RequestID, SubmissionSHA256: digest, Submission: sub, Outcome: "admitted", RequestID: r.RequestID, EffectSequence: int64(tail + 2)}).Encode()
	if err != nil {
		return RequestState{}, false, err
	}
	receiptDraft := command
	receiptDraft.Type, receiptDraft.Payload = ledger.TypePromotionReceipt, receiptPayload
	group := []ledger.Draft{command, drafts[0], drafts[1], receiptDraft}
	undo, err := s.apply(ctx, group, tail+1, true)
	if err != nil {
		return RequestState{}, false, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	ack, err := s.store.SubmitAt(ctx, tail, command, group[1:])
	if err != nil {
		undo()
		if errors.Is(err, appender.ErrUncertain) || errors.Is(err, appender.ErrPoisoned) {
			s.poisoned = true
			return RequestState{}, true, fmt.Errorf("%w: %w", ErrPoisoned, err)
		}
		if errors.Is(err, ledgerstore.ErrCommandMismatch) {
			err = ErrRequestMismatch
		}
		return RequestState{}, false, err
	}
	if ack.Duplicate {
		undo()
		if previous, found, err := s.identity(r); found && err == nil {
			return previous, false, nil
		}
		s.poisoned = true
		return RequestState{}, false, fmt.Errorf("%w: %w", ErrPoisoned, &InconsistentError{Seq: ack.First, Detail: "duplicate promotion missing from workspace state"})
	}
	request := s.requests[r.RequestID]
	request.sequence = ack.First + 1
	s.requests[r.RequestID] = request
	token.keepSlot()
	return request.state, true, nil
}
