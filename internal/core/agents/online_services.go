package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"slices"
	"strings"
	"sync"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/credentials"
	"github.com/Darius-PJ/dwarf-harness/internal/core/online"
	"github.com/Darius-PJ/dwarf-harness/internal/core/webread"
)

// OnlineFailure carries a closed cause, never remote or platform error text.
type OnlineFailure string

func (f OnlineFailure) Error() string { return string(f) }

type OnlineService struct {
	ServiceID, BindingID uuid.UUID
	Name                 string
	Version              int64
	Connected            bool
	DisabledCause        string
	Catalogue            ledger.ObjectRef
}
type OnlineReceipt struct {
	CommandID, ServiceID uuid.UUID
	Operation            string
	Sequence             uint64
	Replayed             bool
}
type OnlineLook struct {
	OnlineReceipt
	Catalogue ledger.ObjectRef
	Entries   []ledger.OnlineCatalogueEntry
}
type onlineSession interface {
	Call(string, []byte, func() bool) online.Result
	Reflected([]byte) bool
	Close()
}
type onlineListFunc func(context.Context, string, []byte, func() bool) (onlineSession, []json.RawMessage, string)
type onlineBindFunc func(string) (*credentials.Secret, error)
type onlineBinding struct {
	id         uuid.UUID
	credential *credentials.Secret
	cause      string
}
type onlineRuntime struct {
	startup   bool // protected by Service.mu; never held across credential release
	publishMu sync.Mutex
	bindings  map[uuid.UUID]onlineBinding
	// The slot also owns a disconnected binding until its borrow has ended.
	slots map[uuid.UUID]string
}

func (r *onlineRuntime) init() {
	r.bindings = map[uuid.UUID]onlineBinding{}
	r.slots = map[uuid.UUID]string{}
}
func (s *Service) onlineStartupReady() bool {
	if s.online.startup || len(s.p.online.pending) != 0 {
		return false
	}
	for id, c := range s.p.online.services {
		if c.connected && s.online.bindings[id].id != c.BindingID {
			return false
		}
	}
	return true
}
func (s *Service) onlineCredential(c onlineConnection) (*credentials.Secret, error) {
	bind := s.deps.onlineBind
	if bind == nil {
		bind = func(locator string) (*credentials.Secret, error) { return credentials.Native(locator).Bind() }
	}
	value, err := bind(c.Source.Locator)
	switch {
	case errors.Is(err, credentials.ErrMissing):
		return nil, OnlineFailure("service_credential_missing")
	case errors.Is(err, credentials.ErrInvalid):
		return nil, OnlineFailure("service_credential_invalid")
	case errors.Is(err, credentials.ErrUnavailable) && (runtime.GOOS != "windows" || runtime.GOARCH != "amd64"):
		return nil, OnlineFailure("service_platform")
	case err != nil || value == nil:
		return nil, OnlineFailure("service_credential_unavailable")
	}
	raw, _ := json.Marshal([]string{c.Name, c.Endpoint, c.Source.Locator})
	err = value.WithBytes(func(b []byte) error {
		if len(b) > 1280 {
			return OnlineFailure("service_credential_invalid")
		}
		if paidContainsSecret(raw, b) || s.onlineReflected(raw) {
			return OnlineFailure("service_credential_reflected")
		}
		return nil
	})
	if err != nil {
		value.Release()
		return nil, err
	}
	return value, nil
}
func (s *Service) installOnlineBinding(c onlineConnection, b onlineBinding) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.p.online.connection(c.ServiceID, 0)
	if err != nil {
		return err
	}
	if b.id != current.BindingID {
		return ErrRevision
	}
	s.online.bindings[c.ServiceID] = b
	return nil
}

func (s *Service) beginOnlineStartup() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.online.startup || s.loop != nil {
		return false
	}
	s.online.startup = true
	return true
}

func (s *Service) endOnlineStartup() {
	s.mu.Lock()
	s.online.startup = false
	s.mu.Unlock()
}

// BindOnlineServices runs after recovery and paid binding, before enabling
// loops. Missing credentials disable that service for this host lifetime.
func (s *Service) BindOnlineServices(ctx context.Context) error {
	if err := s.enter(ctx); err != nil {
		return err
	}
	defer s.active.Done()
	if !s.beginOnlineStartup() {
		return ErrInvalid
	}
	defer s.endOnlineStartup()
	todo, err := queryHistory(ctx, s, nil, func(*historyReadSet) ([]onlineConnection, error) {
		if len(s.p.online.pending) != 0 {
			return nil, ErrRecoveryPending
		}
		var out []onlineConnection
		for id, c := range s.p.online.services {
			if c.connected && s.online.bindings[id].id != c.BindingID {
				out = append(out, c)
			}
		}
		return out, nil
	})
	if err != nil {
		return err
	}
	slices.SortFunc(todo, func(a, b onlineConnection) int { return strings.Compare(a.Name, b.Name) })
	for _, c := range todo {
		value, err := s.onlineCredential(c)
		if err != nil {
			var cause OnlineFailure
			if !errors.As(err, &cause) {
				return err
			}
			if err = s.installOnlineBinding(c, onlineBinding{id: c.BindingID, cause: string(cause)}); err != nil {
				return err
			}
			continue
		}
		a := ledger.OnlineBindArguments{ServiceID: c.ServiceID, ExpectedVersion: c.Version, Version: c.Version + 1, BindingID: uuid.NewV7()}
		_, _, err = s.commitOnline(ctx, uuid.NewV7(), ledger.OnlineSubmission{Schema: 19, Actor: "core", Operation: "online.bind", Arguments: a})
		if err == nil {
			err = s.installOnlineBinding(c, onlineBinding{id: a.BindingID, credential: value})
		}
		if err != nil {
			value.Release()
			return err
		}
	}
	return nil
}
func (s *Service) ListOnline(ctx context.Context) ([]OnlineService, error) {
	return queryHistory(ctx, s, nil, func(*historyReadSet) ([]OnlineService, error) {
		var out []OnlineService
		for id, c := range s.p.online.services {
			b := s.online.bindings[id]
			cause := b.cause
			if c.connected && b.id != c.BindingID {
				cause = "service_credential_unavailable"
			}
			out = append(out, OnlineService{id, c.BindingID, c.Name, c.Version, c.connected, cause, c.Catalogue})
		}
		slices.SortFunc(out, func(a, b OnlineService) int {
			if n := strings.Compare(a.Name, b.Name); n != 0 {
				return n
			}
			return bytes.Compare(a.ServiceID[:], b.ServiceID[:])
		})
		return out, nil
	})
}
func onlineReceipt(g *onlineGroup, id uuid.UUID, prior bool) OnlineReceipt {
	if g == nil {
		return OnlineReceipt{}
	}
	return OnlineReceipt{g.command.CommandID, id, g.sub.Operation, g.sequence, prior}
}
func serviceCommand(g *onlineGroup, id uuid.UUID) bool {
	if g == nil {
		return false
	}
	switch a := g.sub.Arguments.(type) {
	case ledger.OnlineConnectArguments:
		return a.ServiceID == id
	case ledger.OnlineDisconnectArguments:
		return a.ServiceID == id
	case ledger.OnlineCatalogueArguments:
		return a.ServiceID == id && a.Source == "look"
	}
	return false
}
func (s *Service) priorOnline(ctx context.Context, cmd, id uuid.UUID) (*onlineGroup, error) {
	if !validID(cmd) || !validID(id) {
		return nil, ErrInvalid
	}
	return queryHistory(ctx, s, nil, func(reads *historyReadSet) (*onlineGroup, error) {
		m, err := s.findCommand(ctx, reads, cmd, 0, s.p.through)
		if err != nil {
			return nil, err
		}
		if m.found && !serviceCommand(m.online, id) {
			return nil, ErrCommandMismatch
		}
		return m.online, nil
	})
}

// OnlineCommand resolves a lost reply locally. Zero sequence means absent.
func (s *Service) OnlineCommand(ctx context.Context, cmd, id uuid.UUID) (OnlineReceipt, error) {
	g, err := s.priorOnline(ctx, cmd, id)
	return onlineReceipt(g, id, true), err
}

func (s *Service) onlineSlot(c onlineConnection, connect bool) (*credentials.Secret, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := c.ServiceID
	if _, busy := s.online.slots[id]; busy {
		return nil, OnlineFailure("service_limit")
	}
	var value *credentials.Secret
	if connect {
		if err := s.p.online.available(id, c.Name); err != nil {
			return nil, err
		}
		count := 0
		for _, v := range s.p.online.services {
			if v.connected {
				count++
			}
		}
		for pending, name := range s.online.slots {
			if !s.p.online.services[pending].connected {
				count++
				if strings.EqualFold(name, c.Name) {
					return nil, OnlineFailure("service_limit")
				}
			}
		}
		if count >= 16 {
			return nil, OnlineFailure("service_limit")
		}
	} else {
		if _, err := s.p.online.connection(id, c.Version); err != nil {
			return nil, err
		}
		b := s.online.bindings[id]
		if b.cause != "" {
			return nil, OnlineFailure(b.cause)
		}
		if b.id != c.BindingID || b.credential == nil {
			return nil, OnlineFailure("service_credential_unavailable")
		}
		value = b.credential
	}
	s.online.slots[id] = c.Name
	return value, nil
}
func (s *Service) releaseOnline(id uuid.UUID, slot bool) {
	s.mu.Lock()
	if slot {
		delete(s.online.slots, id)
	}
	var value *credentials.Secret
	if _, busy := s.online.slots[id]; !busy && !s.p.online.services[id].connected {
		value = s.online.bindings[id].credential
		delete(s.online.bindings, id)
	}
	s.mu.Unlock()
	if value != nil {
		value.Release()
	}
}
func (s *Service) listOnline(ctx context.Context, c onlineConnection, b []byte, allow func() bool) (onlineSession, []json.RawMessage, string) {
	if !allow() {
		return nil, nil, "right_taken"
	}
	if s.deps.onlineList != nil {
		return s.deps.onlineList(ctx, c.Endpoint, b, allow)
	}
	return online.List(ctx, c.Endpoint, b, allow)
}
func (s *Service) observeOnline(c onlineConnection, session onlineSession, raw []json.RawMessage) (ledger.ObjectRef, error) {
	cat := ledger.OnlineCatalogue{Schema: 1, ServiceID: c.ServiceID, Entries: make([]ledger.OnlineCatalogueEntry, 0, len(raw))}
	for _, data := range raw {
		if session.Reflected(data) || s.onlineReflected(data) {
			return ledger.ObjectRef{}, OnlineFailure("service_credential_reflected")
		}
		canonical, digest, name, err := ledger.CanonicalOnlineDescriptor(data)
		if err != nil {
			return ledger.ObjectRef{}, OnlineFailure("service_protocol_invalid")
		}
		e := ledger.OnlineCatalogueEntry{Name: name, Descriptor: canonical, DescriptorSHA256: digest}
		e.Revision = onlineRevision(c.entries, e, c.Version+1)
		cat.Entries = append(cat.Entries, e)
	}
	slices.SortFunc(cat.Entries, func(a, b ledger.OnlineCatalogueEntry) int { return strings.Compare(a.Name, b.Name) })
	encoded, err := cat.Encode()
	if err != nil {
		return ledger.ObjectRef{}, OnlineFailure("service_too_large")
	}
	if session.Reflected(encoded) || s.onlineReflected(encoded) {
		return ledger.ObjectRef{}, OnlineFailure("service_credential_reflected")
	}
	return s.publishOnline(encoded)
}
func (s *Service) ownerCatalogue(ctx context.Context, c onlineConnection, value *credentials.Secret) (ledger.ObjectRef, error) {
	var ref ledger.ObjectRef
	allow := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		if ctx.Err() != nil || s.poisoned || s.closed {
			return false
		}
		if !c.connected {
			return s.p.online.available(c.ServiceID, c.Name) == nil
		}
		_, err := s.p.online.connection(c.ServiceID, c.Version)
		return err == nil
	}
	err := value.WithBytes(func(b []byte) error {
		session, raw, cause := s.listOnline(ctx, c, b, allow)
		if cause != "" {
			return OnlineFailure(cause)
		}
		defer session.Close()
		var err error
		ref, err = s.observeOnline(c, session, raw)
		return err
	})
	return ref, err
}
func (s *Service) ConnectOnline(ctx context.Context, cmd, id uuid.UUID, name, endpoint, locator string) (OnlineReceipt, error) {
	if err := s.enter(ctx); err != nil {
		return OnlineReceipt{}, err
	}
	defer s.active.Done()
	prior, err := s.priorOnline(ctx, cmd, id)
	if err != nil {
		return OnlineReceipt{}, err
	}
	if prior != nil {
		a, ok := prior.sub.Arguments.(ledger.OnlineConnectArguments)
		if !ok || a.Name != name || a.Endpoint != endpoint || a.Source.Locator != locator {
			return OnlineReceipt{}, ErrCommandMismatch
		}
		return onlineReceipt(prior, id, true), nil
	}
	addr, ok := webread.Parse(endpoint)
	if !ok || addr.Site().Scheme != "https" || strings.ContainsAny(endpoint, "?#") {
		return OnlineReceipt{}, OnlineFailure("service_address_invalid")
	}
	a := ledger.OnlineConnectArguments{ServiceID: id, Name: name, Endpoint: endpoint, BindingID: uuid.NewV7(), Source: ledger.OnlineCredentialSource{Kind: "windows_credential_manager", Locator: locator}}
	if !validOnlineSetup(a) {
		return OnlineReceipt{}, ErrInvalid
	}
	c := onlineConnection{OnlineConnectArguments: a}
	if _, err = s.onlineSlot(c, true); err != nil {
		return OnlineReceipt{}, err
	}
	defer s.releaseOnline(id, true)
	value, err := s.onlineCredential(c)
	if err != nil {
		return OnlineReceipt{}, err
	}
	defer func() {
		if value != nil {
			value.Release()
		}
	}()
	a.Catalogue, err = s.ownerCatalogue(ctx, c, value)
	if err != nil {
		return OnlineReceipt{}, err
	}
	a.Version = 1
	g, priorCommit, err := s.commitOnline(ctx, cmd, ledger.OnlineSubmission{Schema: 19, Actor: "owner", Operation: "online.connect", Arguments: a})
	if err == nil && !priorCommit {
		err = s.installOnlineBinding(c, onlineBinding{id: a.BindingID, credential: value})
		if err == nil {
			value = nil
		}
	}
	return onlineReceipt(g, id, priorCommit), err
}
func validOnlineSetup(a ledger.OnlineConnectArguments) bool {
	// Check all setup fields against the frozen codec before opening a source
	// or using the network. The empty catalogue is a legal initial observation.
	cat := ledger.OnlineCatalogue{Schema: 1, ServiceID: a.ServiceID, Entries: []ledger.OnlineCatalogueEntry{}}
	raw, err := cat.Encode()
	if err != nil {
		return false
	}
	a.Version = 1
	a.Catalogue.Bytes = int64(len(raw))
	a.Catalogue.SHA256, _ = cat.Digest()
	_, err = (ledger.OnlineSubmission{Schema: 19, Actor: "owner", Operation: "online.connect", Arguments: a}).Encode()
	return err == nil
}
func (s *Service) currentOnline(ctx context.Context, id uuid.UUID) (onlineConnection, error) {
	return queryHistory(ctx, s, nil, func(*historyReadSet) (onlineConnection, error) { return s.p.online.connection(id, 0) })
}
func (s *Service) LookOnline(ctx context.Context, cmd, id uuid.UUID, action string) (OnlineLook, error) {
	if err := s.enter(ctx); err != nil {
		return OnlineLook{}, err
	}
	defer s.active.Done()
	g, err := s.priorOnline(ctx, cmd, id)
	if err != nil {
		return OnlineLook{}, err
	}
	prior := g != nil
	if prior && g.sub.Operation != "online.catalogue" {
		return OnlineLook{}, ErrCommandMismatch
	}
	c, err := s.currentOnline(ctx, id)
	if err != nil {
		return OnlineLook{}, err
	}
	if !prior {
		value, err := s.onlineSlot(c, false)
		if err != nil {
			return OnlineLook{}, err
		}
		defer s.releaseOnline(id, true)
		ref, err := s.ownerCatalogue(ctx, c, value)
		if err != nil {
			return OnlineLook{}, err
		}
		a := ledger.OnlineCatalogueArguments{ServiceID: id, ExpectedVersion: c.Version, Version: c.Version + 1, Source: "look", Catalogue: ref}
		g, prior, err = s.commitOnline(ctx, cmd, ledger.OnlineSubmission{Schema: 19, Actor: "owner", Operation: "online.catalogue", Arguments: a})
		if err != nil {
			return OnlineLook{}, err
		}
	}
	ref := g.sub.Arguments.(ledger.OnlineCatalogueArguments).Catalogue
	out := OnlineLook{OnlineReceipt: onlineReceipt(g, id, prior), Catalogue: ref}
	raw, err := s.readOnline(ref)
	if err != nil {
		return out, err
	}
	if s.onlineReflected(raw) {
		return out, OnlineFailure("service_credential_reflected")
	}
	cat, err := ledger.DecodeOnlineCatalogue(raw)
	if err != nil {
		return out, ErrIntegrity
	}
	if action != "" {
		entry, ok := onlineEntry(cat.Entries, action)
		if !ok {
			return out, OnlineFailure("service_action_missing")
		}
		out.Entries = []ledger.OnlineCatalogueEntry{entry}
	} else {
		out.Entries = cat.Entries
	}
	return out, nil
}
func (s *Service) DisconnectOnline(ctx context.Context, cmd, id uuid.UUID) (OnlineReceipt, error) {
	if err := s.enter(ctx); err != nil {
		return OnlineReceipt{}, err
	}
	defer s.active.Done()
	prior, err := s.priorOnline(ctx, cmd, id)
	if err != nil {
		return OnlineReceipt{}, err
	}
	if prior != nil {
		if prior.sub.Operation != "online.disconnect" {
			return OnlineReceipt{}, ErrCommandMismatch
		}
		return onlineReceipt(prior, id, true), nil
	}
	c, err := s.currentOnline(ctx, id)
	if err != nil {
		return OnlineReceipt{}, err
	}
	a := ledger.OnlineDisconnectArguments{ServiceID: id, ExpectedVersion: c.Version, Version: c.Version + 1}
	g, duplicate, err := s.commitOnline(ctx, cmd, ledger.OnlineSubmission{Schema: 19, Actor: "owner", Operation: "online.disconnect", Arguments: a})
	if err == nil {
		s.releaseOnline(id, false)
	}
	return onlineReceipt(g, id, duplicate), err
}
