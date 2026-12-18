package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"unicode/utf8"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/credentials"
	"github.com/Darius-PJ/dwarf-harness/internal/core/inspection"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

// InspectionVeto snapshots all resident versions, not just the selected origin.
// The connection's private leaf may span this call; no shared Core lock spans a
// Secret borrow. Revoked/released versions and never-held secrets are not known.
func (s *Service) InspectionVeto(class inspection.ContentClass, body []byte) inspection.VetoResult {
	s.mu.Lock()
	var secrets []*credentials.Secret
	if s.paid != nil {
		for _, secret := range s.paid.secrets {
			secrets = append(secrets, secret)
		}
	}
	for id := range s.p.paidCredentials {
		if s.paid == nil || s.paid.secrets[id] == nil {
			s.mu.Unlock()
			return inspection.GuardUnavailable
		}
	}
	s.mu.Unlock()
	if !inspectionContent(body, class, nil) {
		return inspection.Undecodable
	}
	for _, secret := range secrets {
		matched := false
		if secret == nil {
			return inspection.GuardUnavailable
		}
		err := secret.WithBytes(func(key []byte) error {
			matched = bytes.Contains(body, key)
			inspectionContent(body, class, func(text string) {
				if bytes.Contains([]byte(text), key) {
					matched = true
				}
			})
			return nil
		})
		if err != nil {
			return inspection.GuardUnavailable
		}
		if matched {
			return inspection.Match
		}
	}
	return inspection.Clean
}

func inspectionContent(body []byte, class inspection.ContentClass, visit func(string)) bool {
	if !utf8.Valid(body) || bytes.IndexByte(body, 0) >= 0 {
		return false
	}
	if class == inspection.Text {
		return true
	}
	jsonTokens := func(raw []byte) bool {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		depth, roots := 0, 0
		for {
			token, err := d.Token()
			if err == io.EOF {
				return depth == 0 && roots == 1
			}
			if err != nil {
				return false
			}
			if delim, ok := token.(json.Delim); ok {
				if delim == '{' || delim == '[' {
					if depth == 0 {
						roots++
					}
					depth++
				} else {
					depth--
					if depth < 0 {
						return false
					}
				}
			} else {
				if depth == 0 {
					roots++
				}
				if text, ok := token.(string); ok && visit != nil {
					visit(text)
				}
			}
			if roots > 1 {
				return false
			}
		}
	}
	switch class {
	case inspection.JSON:
		return jsonTokens(body)
	case inspection.JSONLines, inspection.CutJSONLines:
		if class == inspection.CutJSONLines && len(body) > 0 && body[len(body)-1] != '\n' {
			body = body[:bytes.LastIndexByte(body, '\n')+1]
		}
		for line := range bytes.SplitSeq(body, []byte{'\n'}) {
			if len(bytes.TrimSpace(line)) > 0 && !jsonTokens(line) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// ReadInspectionObject accepts references only from a verified operational
// record. It never uses a supplied path, a materialization or a current head.
func (s *Service) ReadInspectionObject(ctx context.Context, source ledger.Record, artifact string) ([]byte, error) {
	if err := s.enter(ctx); err != nil {
		return nil, err
	}
	defer s.active.Done()
	if source.ColonyID != s.store.Colony() || source.Seq == 0 || source.Seq > s.store.Durable() {
		return nil, ErrInvalid
	}
	var ref ledger.ObjectRef
	switch source.Type {
	case ledger.TypeRuntimeToolStarted:
		p, err := ledger.DecodeRuntimeToolStarted(source.Payload)
		if err != nil {
			return nil, err
		}
		if artifact != "argument" {
			return nil, ErrInvalid
		}
		ref = p.RequestObject
	case ledger.TypeRuntimeToolResult:
		p, err := ledger.DecodeRuntimeToolResult(source.Payload)
		if err != nil {
			return nil, err
		}
		if artifact != "result" {
			return nil, ErrInvalid
		}
		ref = p.ResultObject
	case ledger.TypeRuntimeTurnResult:
		p, err := ledger.DecodeRuntimeTurnResult(source.Payload)
		if err != nil {
			return nil, err
		}
		if artifact != "final" || p.FinalMessageObject == nil {
			return nil, ErrInvalid
		}
		ref = *p.FinalMessageObject
	default:
		return nil, ErrInvalid
	}
	s.mu.Lock()
	a, ok := s.p.agents[source.AgentID]
	valid := ok && a.session == source.ExecutionSessionID && source.ContextID != (uuid.UUID{})
	directory := a.directory
	s.mu.Unlock()
	if !valid {
		return nil, ErrNotBound
	}
	path, err := newPrivateScope(s.colony, directory, source.ContextID.String(), &s.dirs)
	if err != nil {
		return nil, err
	}
	return readObject(path, Head{SHA256: ref.SHA256, Bytes: ref.Bytes})
}

type inspectionCauseRing struct {
	// Leaf: only copies of closed values; never acquire any lock under mu.
	mu          sync.Mutex
	rows        [32]inspection.Cause
	next, count int
}

func (r *inspectionCauseRing) capture(c inspection.Cause) {
	if c.Code == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.count {
		if r.rows[i].TurnID == c.TurnID {
			r.rows[i] = c
			return
		}
	}
	r.rows[r.next] = c
	r.next = (r.next + 1) % len(r.rows)
	r.count = min(r.count+1, len(r.rows))
}
func inspectionCause(origin ledger.Origin, turn uuid.UUID, err error, wait string) inspection.Cause {
	c := inspection.Cause{AgentID: origin.AgentID, ContextID: origin.ContextID, TurnID: turn, Class: "unavailable", LiveInHost: true}
	var paid *RefusalCause
	var busy *BusyError
	var checks *session.ChecksError
	switch {
	case errors.As(err, &paid):
		c.Code, c.ScopeKind, c.ScopeID, c.RouteID, c.CredentialScopeID = paid.Code, paid.Scope.Kind, paid.Scope.ID, paid.RouteID, paid.CredentialScopeID
		if errors.Is(err, ErrDenied) {
			c.Class = "denied"
		}
	case errors.As(err, &busy):
		c.Class, c.Code, c.ScopeKind, c.ScopeID = "busy", busy.Reason, busy.Scope.Kind, busy.Scope.ID
	case errors.As(err, &checks):
		c.Code, c.RunID = checks.Cause.Code, checks.Cause.RunID
	case errors.Is(err, ErrDenied):
		c.Class, c.Code = "denied", "required_authority_missing"
	case errors.Is(err, session.ErrEligibilityHeld):
		c.Class, c.Code = "denied", "eligibility_held"
	case err != nil:
		c.Code = loopFailureReason(err)
	case wait != "":
		c.Class, c.Code = "busy", wait
	}
	return c
}

func (s *Service) InspectionCauses(turn uuid.UUID) []inspection.Cause {
	s.mu.Lock()
	r := s.loop
	var rows []inspection.Cause
	if runtime := s.validation; runtime != nil && runtime.midTurnFailure != nil {
		for id, plan := range runtime.pending {
			run := s.p.midturn[id]
			if plan.midturn == nil || run == nil || run.ending != nil || run.turn != turn {
				continue
			}
			rows = append(rows, inspection.Cause{Class: "unavailable", Code: "checks_recording_failed", AgentID: run.origin.AgentID, ContextID: run.origin.ContextID, TurnID: turn, RunID: id, LiveInHost: true})
			if len(rows) == 32 {
				break
			}
		}
	}
	s.mu.Unlock()
	if r != nil {
		r.ownerCauses.mu.Lock()
		for i := 0; i < r.ownerCauses.count && len(rows) < 32; i++ {
			c := r.ownerCauses.rows[i]
			if c.TurnID == turn {
				rows = append(rows, c)
			}
		}
		r.ownerCauses.mu.Unlock()
	}
	return rows
}

func (s *Service) InspectionRunLive(run uuid.UUID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.validation != nil && s.validation.pending[run].midturn != nil
}
