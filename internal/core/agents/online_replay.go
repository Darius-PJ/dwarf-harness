package agents

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

type onlineGroup struct {
	sequence uint64
	typ      string
	command  ledger.Command
	sub      ledger.OnlineSubmission
}

func (g *onlineGroup) end() ledger.OnlineEndArguments {
	return g.sub.Arguments.(ledger.OnlineEndArguments)
}
func onlineType(typ string) bool {
	return typ == ledger.TypeRuntimeOnlineServiceChanged || typ == ledger.TypeRuntimeOnlineActionRequested || typ == ledger.TypeRuntimeOnlineActionEnded
}
func decodeOnlineEffect(typ string, raw json.RawMessage) (ledger.RuntimeOnlineServiceChanged, error) {
	switch typ {
	case ledger.TypeRuntimeOnlineActionRequested:
		v, err := ledger.DecodeRuntimeOnlineActionRequested(raw)
		return ledger.RuntimeOnlineServiceChanged(v), err
	case ledger.TypeRuntimeOnlineActionEnded:
		v, err := ledger.DecodeRuntimeOnlineActionEnded(raw)
		return ledger.RuntimeOnlineServiceChanged(v), err
	default:
		return ledger.DecodeRuntimeOnlineServiceChanged(raw)
	}
}
func decodeOnlineFamily(d []ledger.Draft, first uint64) (*onlineGroup, error) {
	if !slices.ContainsFunc(d, func(r ledger.Draft) bool { return onlineType(r.Type) }) {
		return nil, nil
	}
	if len(d) != 2 || d[0].Type != ledger.TypeCommand {
		return nil, inconsistent(first, "online command group")
	}
	effect, err := decodeOnlineEffect(d[1].Type, d[1].Payload)
	if errors.Is(err, ledger.ErrUnsupportedOnlineService) {
		return nil, fmt.Errorf("%w at sequence %d", err, first+1)
	}
	cmd, cmdErr := ledger.DecodeCommand(d[0].Payload)
	if err != nil || cmdErr != nil || cmd.CommandID != effect.CommandID || cmd.SubmissionSHA256 != effect.SubmissionSHA256 {
		return nil, inconsistent(first, "online receipt binding")
	}
	sub := effect.Submission
	for _, r := range d {
		if r.TypeVersion != 1 || r.Actor != ledger.Actor(sub.Actor) || r.OperationID != cmd.CommandID || r.AgentID != sub.Origin.AgentID || r.ExecutionSessionID != sub.Origin.SessionID || r.ContextID != sub.Origin.ContextID || r.TurnID != sub.TurnID || r.MeasurementPath != "" || len(r.BodyRefs) != 0 {
			return nil, inconsistent(first, "online command envelope")
		}
	}
	return &onlineGroup{first + 1, d[1].Type, cmd, sub}, nil
}

// Accepted catalogues are immutable. Only current connections keep descriptor
// bytes; historical selectors need identities and the explicit reading claim.
type onlineConnection struct {
	ledger.OnlineConnectArguments
	connected bool
	entries   []ledger.OnlineCatalogueEntry
}
type onlineProjection struct {
	firstGive uint64
	services  map[uuid.UUID]onlineConnection
	bindings  map[uuid.UUID]bool
	pins      map[ledger.Digest][]OnlineActionPin
	grants    map[uuid.UUID]ledger.ToolRightsService
	pending   map[uint64]*onlineGroup
	unknown   map[uuid.UUID]bool
}

func newOnlineProjection() onlineProjection {
	return onlineProjection{services: map[uuid.UUID]onlineConnection{}, bindings: map[uuid.UUID]bool{}, pins: map[ledger.Digest][]OnlineActionPin{}, grants: map[uuid.UUID]ledger.ToolRightsService{}, pending: map[uint64]*onlineGroup{}, unknown: map[uuid.UUID]bool{}}
}
func (s *Service) publishOnline(raw []byte) (ledger.ObjectRef, error) {
	s.online.publishMu.Lock()
	defer s.online.publishMu.Unlock()
	path := []string{s.colony, "online", "objects"}
	if err := s.dirs.checkDirectories(path, true); err != nil {
		return ledger.ObjectRef{}, err
	}
	digest, err := publishBoundedObject(filepath.Join(path...), raw, ledger.MaxOnlineObjectBytes)
	return ledger.ObjectRef{SHA256: digest, Bytes: int64(len(raw))}, err
}
func (s *Service) readOnline(ref ledger.ObjectRef) ([]byte, error) {
	path := []string{s.colony, "online", "objects"}
	if ref.Bytes < 1 || ref.Bytes > ledger.MaxOnlineObjectBytes || s.dirs.checkDirectories(path, false) != nil {
		return nil, ErrIntegrity
	}
	return readBoundedObject(filepath.Join(path...), Head{SHA256: ref.SHA256, Bytes: ref.Bytes})
}
func onlineEntry(entries []ledger.OnlineCatalogueEntry, name string) (ledger.OnlineCatalogueEntry, bool) {
	i, ok := slices.BinarySearchFunc(entries, name, func(e ledger.OnlineCatalogueEntry, n string) int { return strings.Compare(e.Name, n) })
	if !ok {
		return ledger.OnlineCatalogueEntry{}, false
	}
	return entries[i], true
}
func onlineRevision(old []ledger.OnlineCatalogueEntry, e ledger.OnlineCatalogueEntry, version int64) int64 {
	if prev, ok := onlineEntry(old, e.Name); ok && bytes.Equal(prev.Descriptor, e.Descriptor) {
		return prev.Revision
	}
	return version
}
func (s *Service) loadCatalogue(c onlineConnection) ([]ledger.OnlineCatalogueEntry, error) {
	raw, err := s.readOnline(c.Catalogue)
	if err != nil {
		return nil, err
	}
	cat, err := ledger.DecodeOnlineCatalogue(raw)
	if err != nil || cat.ServiceID != c.ServiceID {
		return nil, ErrIntegrity
	}
	canonical, err := cat.Encode()
	if err != nil || !bytes.Equal(raw, canonical) {
		return nil, ErrIntegrity
	}
	for _, e := range cat.Entries {
		if e.Revision != onlineRevision(c.entries, e, c.Version) {
			return nil, ErrIntegrity
		}
	}
	return cat.Entries, nil
}
func (p *onlineProjection) available(id uuid.UUID, name string) error {
	if _, ok := p.services[id]; ok {
		return ErrInvalid
	}
	count := 0
	for _, c := range p.services {
		if c.connected {
			count++
			if strings.EqualFold(c.Name, name) {
				return ErrInvalid
			}
		}
	}
	if count >= 16 {
		return OnlineFailure("service_limit")
	}
	return nil
}
func (p *onlineProjection) connection(id uuid.UUID, version int64) (onlineConnection, error) {
	c, ok := p.services[id]
	if !ok {
		return c, OnlineFailure("service_unknown")
	}
	if !c.connected {
		return c, OnlineFailure("service_disconnected")
	}
	if version != 0 && c.Version != version {
		return c, OnlineFailure("service_catalogue_changed")
	}
	return c, nil
}
func (s *Service) planOnline(ctx context.Context, reads *historyReadSet, g *onlineGroup) (func(), error) {
	p, sub, through := &s.p.online, g.sub, g.sequence-2
	if a, ok := sub.Arguments.(ledger.OnlineCallArguments); ok {
		tool, ok := s.p.loopTools[a.ToolID]
		if !ok || tool.start.Operation != "service."+a.Kind || tool.start.EffectCommandID != g.command.CommandID || tool.origin != sub.Origin || tool.start.ParentTurnID != sub.TurnID || tool.start.ToolID != a.ToolID || int64(tool.sequence) != a.StartedSequence || tool.start.RequestSHA256 != a.RequestSHA256 || !s.p.registeredOrigin(sub.Origin) {
			return nil, ErrInvalid
		}
		if err := s.onlineAuthority(ctx, reads, sub.Origin, sub.TurnID, g.command.CommandID, a, through); err != nil {
			return nil, err
		}
		return func() { p.pending[g.sequence] = g }, nil
	}
	if turn, err := s.promisedContinuation(ctx, reads, g.command.CommandID, through); err != nil {
		return nil, err
	} else if turn != (uuid.UUID{}) {
		return nil, ErrCommandMismatch
	}
	var c onlineConnection
	var err error
	var catalogue, binding bool
	switch a := sub.Arguments.(type) {
	case ledger.OnlineEndArguments:
		seq := uint64(a.RequestSequence)
		req := p.pending[seq]
		if req == nil || req.sub.Origin != sub.Origin || req.sub.TurnID != sub.TurnID {
			return nil, ErrInvalid
		}
		return func() {
			delete(p.pending, seq)
			if a.Outcome == "unknown" {
				p.unknown[sub.TurnID] = true
			}
		}, nil
	case ledger.OnlineConnectArguments:
		if err = p.available(a.ServiceID, a.Name); err != nil {
			return nil, err
		}
		c = onlineConnection{OnlineConnectArguments: a, connected: true}
		catalogue, binding = true, true
	case ledger.OnlineCatalogueArguments:
		c, err = p.connection(a.ServiceID, a.ExpectedVersion)
		c.Version, c.Catalogue = a.Version, a.Catalogue
		catalogue = true
	case ledger.OnlineBindArguments:
		c, err = p.connection(a.ServiceID, a.ExpectedVersion)
		c.Version, c.BindingID = a.Version, a.BindingID
		binding = true
	case ledger.OnlineDisconnectArguments:
		c, err = p.connection(a.ServiceID, a.ExpectedVersion)
		c.Version, c.connected, c.entries = a.Version, false, nil
	default:
		return nil, ErrInvalid
	}
	if err != nil {
		return nil, err
	}
	if binding && p.bindings[c.BindingID] {
		return nil, ErrInvalid
	}
	var pins []OnlineActionPin
	if catalogue {
		c.entries, err = s.loadCatalogue(c)
		if err != nil {
			return nil, err
		}
		for _, e := range c.entries {
			pins = append(pins, onlinePin(c.ServiceID, e))
		}
	}
	return func() {
		p.services[c.ServiceID] = c
		if binding {
			p.bindings[c.BindingID] = true
		}
		if catalogue {
			p.pins[c.Catalogue.SHA256] = pins
		}
	}, nil
}

func (s *Service) onlineEnd(ctx context.Context, reads *historyReadSet, seq, through uint64) (*onlineGroup, error) {
	k := directoryKey{kind: directoryOnlineEnd, version: int64(seq)}
	if matches, ok := s.history.fileProgress(ctx, k, seq, through); ok {
		if len(matches) == 0 {
			return nil, nil
		}
		return matches[0].online, nil
	}
	return foldDirectory(ctx, s, reads, k, seq, through, directoryReadSelection{Purpose: "online_end"}, func(out **onlineGroup, c ledger.Commit) error {
		g, err := decodeOnlineFamily(draftsOf(c), c.First)
		if err != nil {
			return err
		}
		if g != nil && g.typ == ledger.TypeRuntimeOnlineActionEnded && g.end().RequestSequence == int64(seq) {
			*out = g
		}
		return nil
	})
}
func (s *Service) commitOnline(ctx context.Context, id uuid.UUID, sub ledger.OnlineSubmission) (*onlineGroup, bool, error) {
	digest, err := sub.Digest()
	if err != nil {
		return nil, false, err
	}
	v := ledger.RuntimeOnlineServiceChanged{CommandID: id, SubmissionSHA256: digest, Submission: sub}
	var effect paidEncoding = v
	typ := ledger.TypeRuntimeOnlineServiceChanged
	switch sub.Operation {
	case "online.call":
		typ, effect = ledger.TypeRuntimeOnlineActionRequested, ledger.RuntimeOnlineActionRequested(v)
	case "online.end":
		typ, effect = ledger.TypeRuntimeOnlineActionEnded, ledger.RuntimeOnlineActionEnded(v)
	}
	var drafts []ledger.Draft
	for i, p := range []paidEncoding{ledger.Command{CommandID: id, SubmissionSHA256: digest}, effect} {
		raw, err := p.Encode()
		if err != nil {
			return nil, false, err
		}
		drafts = append(drafts, ledger.Draft{Type: []string{ledger.TypeCommand, typ}[i], TypeVersion: 1, Actor: ledger.Actor(sub.Actor), AgentID: sub.Origin.AgentID, ExecutionSessionID: sub.Origin.SessionID, ContextID: sub.Origin.ContextID, TurnID: sub.TurnID, OperationID: id, Payload: raw})
	}
	m, prior, err := s.commitFileEffect(ctx, drafts, true)
	return m.online, prior, err
}
func (s *Service) finishOnline(req *onlineGroup, end ledger.OnlineEndArguments) (*onlineGroup, error) {
	end.RequestSequence = int64(req.sequence)
	sub := req.sub
	sub.Actor, sub.Operation, sub.Arguments = "core", "online.end", end
	g, _, err := s.commitOnline(context.Background(), uuid.NewV7(), sub)
	if err != nil {
		s.mu.Lock()
		s.poisoned = true
		s.mu.Unlock()
		return nil, errors.Join(ErrRecoveryPending, err)
	}
	return g, nil
}

// RecoverOnlineActions closes only requests still unmatched at this prefix.
// No binding, network or session is involved in recovery.
func (s *Service) RecoverOnlineActions(ctx context.Context) error {
	if err := s.enter(ctx); err != nil {
		return err
	}
	defer s.active.Done()
	if !s.beginOnlineStartup() {
		return ErrInvalid
	}
	defer s.endOnlineStartup()
	pending, err := queryHistory(ctx, s, nil, func(*historyReadSet) ([]*onlineGroup, error) {
		var out []*onlineGroup
		for _, req := range s.p.online.pending {
			out = append(out, req)
		}
		return out, nil
	})
	if err != nil {
		return err
	}
	slices.SortFunc(pending, func(a, b *onlineGroup) int { return cmp.Compare(a.sequence, b.sequence) })
	for _, req := range pending {
		if _, err := s.finishOnline(req, ledger.OnlineEndArguments{Outcome: "unknown", Cause: "host_lost"}); err != nil {
			return err
		}
	}
	return nil
}
