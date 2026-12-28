package ledger

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"unicode/utf8"
	"uuid"
)

// F3-160 also uses TypeRuntimeGrantIssued and TypeRuntimeGrantRevoked at
// version 2. The receipt is version 1 (D207).
const TypeRuntimeToolRightsReceipt = "runtime.tool_rights_receipt"

// ErrUnsupportedToolRights means the record uses a well-formed token this
// build cannot interpret. Grant replay must stop, not skip the change.
var ErrUnsupportedToolRights = errors.New("ledger: unsupported tool rights")

var toolRightsBundles = map[string]struct {
	region     string
	operations []string
}{
	"read":   {"workspace", []string{"file.read", "file.search"}},
	"change": {"workspace", []string{"file.edit", "file.write"}},
	"checks": {"workspace", []string{"checks.run"}},
	"tasks":  {"assigned_task", []string{"task.cancel", "task.inspect", "task.resume", "task.start", "task.submit", "task.wait"}},
	"finish": {"assigned_task", []string{"task.complete"}},
	"web":    {"web", []string{"web.read"}},
	"search": {"search", []string{"web.search"}},

	"folder_read":   {"folder", []string{"folder.read", "folder.search"}},
	"folder_change": {"folder", []string{"folder.delete", "folder.edit", "folder.rename", "folder.write"}},

	"commands":        {"command", []string{"command.run"}},
	"command_network": {"command", []string{"command.network"}},

	"service_read":   {"service", []string{"service.read"}},
	"service_change": {"service", []string{"service.change"}},
}

// ToolRightsBundle returns the region kind and a fresh, sorted operation
// list for a tool right. An unknown right has no bundle.
func ToolRightsBundle(right string) (region string, operations []string, ok bool) {
	b, ok := toolRightsBundles[right]
	return b.region, slices.Clone(b.operations), ok
}

type ToolRightsGrantee struct {
	Scope   string    `json:"scope"`
	AgentID uuid.UUID `json:"agent_id"`
}

// WebSite is one exact origin, including the port even when it is the default.
type WebSite struct {
	Scheme string `json:"scheme"`
	Host   string `json:"host"`
	Port   int64  `json:"port"`
}

// Valid checks the canonical record form, not reachability or public access.
func (s WebSite) Valid() bool {
	if s.Scheme != "http" && s.Scheme != "https" || s.Port < 1 || s.Port > 65535 {
		return false
	}
	if s.Host == "localhost" {
		return true
	}
	if addr, err := netip.ParseAddr(s.Host); err == nil {
		return addr.Zone() == "" && addr.Unmap().String() == s.Host &&
			!addr.IsUnspecified() && !addr.IsMulticast() && s.Host != "255.255.255.255"
	}
	if len(s.Host) > 253 || !strings.Contains(s.Host, ".") {
		return false
	}
	var last string
	for label := range strings.SplitSeq(s.Host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
		last = label
	}
	return strings.Trim(last, "0123456789") != ""
}

// ToolRightsWeb is embedded in a web region and nested under web in a
// submission. The zero value means no selector, not all_public.
type ToolRightsWeb struct {
	Access string  `json:"access,omitzero"`
	Origin WebSite `json:"origin,omitzero"`
}

// ToolRightsSearch pins a route in a search region and is nested under
// search in a schema-15 submission. The zero value means no selector.
type ToolRightsSearch struct {
	RouteID uuid.UUID `json:"route_id,omitzero"`
}

// ToolRightsFolder binds a recorded path to the directory's native identity.
// It is the same value in a grant region and a schema-15 selector.
type ToolRightsFolder struct {
	FolderID uuid.UUID `json:"folder_id"`
	Platform string    `json:"platform"`
	Path     string    `json:"path"`
	Volume   string    `json:"volume"`
	File     string    `json:"file"`
}

// ToolRightsService pins a give to a catalogue. A take spans all pins
// for the service, optionally limited to one exact action.
type ToolRightsService struct {
	ServiceID       uuid.UUID `json:"service_id"`
	CatalogueSHA256 Digest    `json:"catalogue_sha256,omitzero"`
	Action          string    `json:"action,omitempty"`
}

type ToolRightsRegion struct {
	Kind        string    `json:"kind"`
	WorkspaceID uuid.UUID `json:"workspace_id,omitzero"`
	ToolRightsWeb
	ToolRightsSearch
	Folder  ToolRightsFolder  `json:"folder,omitzero"`
	Service ToolRightsService `json:"service,omitzero"`
}

// RuntimeGrantIssuedV2 gives one agent an owner root, not a delegation.
type RuntimeGrantIssuedV2 struct {
	GrantID                  uuid.UUID         `json:"grant_id"`
	ExpectedAuthorityVersion int64             `json:"expected_authority_version"`
	AuthorityVersion         int64             `json:"authority_version"`
	Grantee                  ToolRightsGrantee `json:"grantee"`
	Operations               []string          `json:"operations"`
	Region                   ToolRightsRegion  `json:"region"`
}

// ToolRightsMask removes operations from an existing grant of either version.
type ToolRightsMask struct {
	GrantID    uuid.UUID `json:"grant_id"`
	Operations []string  `json:"operations"`
}

type RuntimeGrantRevokedV2 struct {
	ExpectedAuthorityVersion int64            `json:"expected_authority_version"`
	AuthorityVersion         int64            `json:"authority_version"`
	AgentID                  uuid.UUID        `json:"agent_id"`
	Grants                   []ToolRightsMask `json:"grants"`
}

// ToolRightsSubmission is the canonical schema-15 preimage. A workspace
// take without WorkspaceID applies across projects. A web take without
// Web applies to all of the agent's web grants. A folder take without
// Folder applies to every folder grant of that right. A search take
// without Search applies to all of the agent's search grants.
type ToolRightsSubmission struct {
	Schema      int64             `json:"schema"`
	Actor       string            `json:"actor"`
	AgentID     uuid.UUID         `json:"agent_id"`
	Action      string            `json:"action"`
	Right       string            `json:"right"`
	WorkspaceID uuid.UUID         `json:"workspace_id,omitzero"`
	Web         ToolRightsWeb     `json:"web,omitzero"`
	Search      ToolRightsSearch  `json:"search,omitzero"`
	Folder      ToolRightsFolder  `json:"folder,omitzero"`
	Service     ToolRightsService `json:"service,omitzero"`
}

type RuntimeToolRightsReceipt struct {
	CommandID        uuid.UUID            `json:"command_id"`
	SubmissionSHA256 Digest               `json:"submission_sha256"`
	Submission       ToolRightsSubmission `json:"submission"`
	Outcome          string               `json:"outcome"`
	AuthorityVersion int64                `json:"authority_version"`
}

// Reuse F3-11's 64 KiB bounds and strict member checks, but keep an unknown
// vocabulary distinct from ErrInvalid. Member errors precede semantic checks.
func encodeToolRightsPayload(typ string, p any, invalid error) (json.RawMessage, error) {
	if errors.Is(invalid, ErrUnsupportedToolRights) {
		return nil, ErrUnsupportedToolRights
	}
	return encodeScopedPayload(typ, p, invalid)
}

func decodeToolRightsPayload(typ string, js json.RawMessage, decode func(*members) error) error {
	err := decodeScopedPayload(typ, js, decode)
	if errors.Is(err, ErrUnsupportedToolRights) {
		return ErrUnsupportedToolRights
	}
	return err
}

func (w ToolRightsWeb) check() error {
	switch w.Access {
	case "site":
		if !w.Origin.Valid() {
			return errors.New("invalid web origin")
		}
	case "all_public":
		if w.Origin != (WebSite{}) {
			return errors.New("all_public forbids an origin")
		}
	default:
		if !scopedToken(w.Access) {
			return errors.New("invalid web access")
		}
		return ErrUnsupportedToolRights
	}
	return nil
}

// Only the region has a kind alongside access. A future access value owns
// its other members, including the meaning (if any) of origin.
func readToolRightsWeb(m *members, alongside ...string) ToolRightsWeb {
	w := ToolRightsWeb{Access: m.text("access")}
	switch w.Access {
	case "site":
		validationClosed(m, append(alongside, "access", "origin")...)
		w.Origin = graphObject(m, "origin", func(b *members) WebSite {
			validationClosed(b, "scheme", "host", "port")
			return WebSite{Scheme: b.text("scheme"), Host: b.text("host"), Port: b.nat("port", true)}
		})
	case "all_public":
		validationClosed(m, append(alongside, "access")...)
	case "":
		// A present but empty selector must never become a take of all grants.
		if m.err == nil {
			m.err = errors.New("empty web access")
		}
	}
	return w
}

func (f ToolRightsFolder) check() error {
	if !scopedToken(f.Platform) {
		return errors.New("invalid folder platform")
	}
	if f.Platform != "windows" {
		return ErrUnsupportedToolRights
	}
	if !isV7(f.FolderID) || len(f.Volume) != 16 || !isLowerHex([]byte(f.Volume)) ||
		len(f.File) != 32 || !isLowerHex([]byte(f.File)) || strings.Trim(f.File, "0") == "" {
		return errors.New("invalid folder identity")
	}
	return checkWindowsPath(f.Path)
}

// Folder identities and command images share a host-independent grammar.
func checkWindowsPath(path string) error {
	if len(path) < 4 || len(path) > 1024 || !utf8.ValidString(path) ||
		path[0] < 'A' || path[0] > 'Z' || path[1:3] != `:\` {
		return errors.New("invalid Windows folder path")
	}
	for part := range strings.SplitSeq(path[3:], `\`) {
		if part == "" || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") ||
			strings.ContainsAny(part, `<>:"/|?*`) || strings.ContainsFunc(part, func(r rune) bool { return r < 0x20 }) {
			return errors.New("invalid Windows folder component")
		}
	}
	return nil
}

func readToolRightsFolder(m *members) ToolRightsFolder {
	f := ToolRightsFolder{Platform: m.text("platform")}
	switch f.Platform {
	case "windows":
		validationClosed(m, "folder_id", "platform", "path", "volume", "file")
		f.FolderID = m.id("folder_id")
		f.Path = m.text("path")
		f.Volume = m.text("volume")
		f.File = m.text("file")
	case "":
		// An empty platform must not turn a selector into a take of all folders.
		if m.err == nil {
			m.err = errors.New("empty folder platform")
		}
	}
	return f
}

func (s ToolRightsService) checkPin(allowBulk bool) error {
	if !isV7(s.ServiceID) || s.CatalogueSHA256 == (Digest{}) ||
		!validOnlineAction(s.Action) && !(allowBulk && s.Action == "*") {
		return errors.New("invalid service pin")
	}
	return nil
}

func readToolRightsService(m *members) ToolRightsService {
	validationClosed(m, "service_id", "catalogue_sha256", "action")
	s := ToolRightsService{ServiceID: m.id("service_id")}
	s.CatalogueSHA256, _ = m.optionalDigest("catalogue_sha256")
	s.Action, _ = m.optionalText("action")
	return s
}

func (r ToolRightsRegion) known() bool {
	for _, b := range toolRightsBundles {
		if b.region == r.Kind {
			return true
		}
	}
	return false
}

// A take has no region member. Check the whole list even after seeing a
// future operation: malformed tokens and unsorted sets are still invalid.
func checkToolRightsOperations(ops []string, region string) error {
	if len(ops) == 0 || len(ops) > 32 || !strictScopedStrings(ops) {
		return errors.New("invalid tool rights operation set")
	}
	var unsupported error
	for _, op := range ops {
		if !validPath(op) || len(op) > 64 {
			return errors.New("invalid tool rights operation")
		}
		known, allowed := false, false
		for _, b := range toolRightsBundles {
			if slices.Contains(b.operations, op) {
				known = true
				if region == "" || region == b.region {
					allowed = true
					break
				}
			}
		}
		if !known {
			unsupported = ErrUnsupportedToolRights
		} else if !allowed {
			return errors.New("tool rights operation outside region")
		}
	}
	return unsupported
}

func (p RuntimeGrantIssuedV2) check() error {
	if !isV7(p.GrantID) || !nextScopedVersion(p.ExpectedAuthorityVersion, p.AuthorityVersion) ||
		!scopedToken(p.Grantee.Scope) || !scopedToken(p.Region.Kind) ||
		p.Grantee.Scope == "agent" && !isV7(p.Grantee.AgentID) {
		return errors.New("invalid tool grant identity, version or scope")
	}
	region := p.Region.Kind
	if !p.Region.known() {
		region = "" // A future kind defines its own members and operation set.
	} else if region == "workspace" && !isV7(p.Region.WorkspaceID) || region != "workspace" && p.Region.WorkspaceID != (uuid.UUID{}) {
		return errors.New("invalid tool grant region")
	} else if region != "web" && p.Region.ToolRightsWeb != (ToolRightsWeb{}) {
		return errors.New("web access outside web region")
	} else if region == "search" && !isV7(p.Region.RouteID) || region != "search" && p.Region.RouteID != (uuid.UUID{}) {
		return errors.New("invalid tool grant search route")
	} else if region != "folder" && p.Region.Folder != (ToolRightsFolder{}) {
		return errors.New("folder outside folder region")
	} else if region != "service" && p.Region.Service != (ToolRightsService{}) {
		return errors.New("service outside service region")
	}
	opErr := checkToolRightsOperations(p.Operations, region)
	if opErr != nil && !errors.Is(opErr, ErrUnsupportedToolRights) {
		return opErr
	}
	if region == "web" {
		if err := p.Region.ToolRightsWeb.check(); err != nil {
			return err
		}
	}
	if region == "folder" {
		if err := p.Region.Folder.check(); err != nil {
			return err
		}
	}
	if region == "service" {
		if err := p.Region.Service.checkPin(!slices.Contains(p.Operations, "service.change")); err != nil {
			return err
		}
	}
	if p.Grantee.Scope != "agent" || region == "" {
		return ErrUnsupportedToolRights
	}
	return opErr
}

func (p RuntimeGrantIssuedV2) Encode() (json.RawMessage, error) {
	return encodeToolRightsPayload(TypeRuntimeGrantIssued, p, p.check())
}

func DecodeRuntimeGrantIssuedV2(js json.RawMessage) (RuntimeGrantIssuedV2, error) {
	var p RuntimeGrantIssuedV2
	err := decodeToolRightsPayload(TypeRuntimeGrantIssued, js, func(m *members) error {
		validationClosed(m, "grant_id", "expected_authority_version", "authority_version", "grantee", "operations", "region")
		p.GrantID = m.id("grant_id")
		p.ExpectedAuthorityVersion = m.nat("expected_authority_version", true)
		p.AuthorityVersion = m.nat("authority_version", true)
		p.Grantee = graphObject(m, "grantee", func(b *members) ToolRightsGrantee {
			g := ToolRightsGrantee{Scope: b.text("scope")}
			if g.Scope == "agent" {
				validationClosed(b, "scope", "agent_id")
			}
			g.AgentID, _ = b.optionalID("agent_id")
			return g
		})
		p.Operations = readScopedStrings(m, "operations")
		p.Region = graphObject(m, "region", func(b *members) ToolRightsRegion {
			r := ToolRightsRegion{Kind: b.text("kind")}
			if r.Kind == "web" {
				r.ToolRightsWeb = readToolRightsWeb(b, "kind")
			} else if r.Kind == "search" {
				validationClosed(b, "kind", "route_id")
				r.RouteID = b.id("route_id")
			} else if r.Kind == "folder" {
				validationClosed(b, "kind", "folder")
				r.Folder = graphObject(b, "folder", readToolRightsFolder)
			} else if r.Kind == "service" {
				validationClosed(b, "kind", "service")
				r.Service = graphObject(b, "service", readToolRightsService)
			} else if r.Kind == "command" {
				validationClosed(b, "kind")
			} else if r.known() {
				validationClosed(b, "kind", "workspace_id")
			}
			r.WorkspaceID, _ = b.optionalID("workspace_id")
			return r
		})
		return p.check()
	})
	if err != nil {
		return RuntimeGrantIssuedV2{}, err
	}
	return p, nil
}

func (p RuntimeGrantRevokedV2) check() error {
	if !isV7(p.AgentID) || !nextScopedVersion(p.ExpectedAuthorityVersion, p.AuthorityVersion) || len(p.Grants) == 0 {
		return errors.New("invalid tool rights take identity, version or grant list")
	}
	var unsupported error
	for i, g := range p.Grants {
		if !isV7(g.GrantID) || i > 0 && bytes.Compare(p.Grants[i-1].GrantID[:], g.GrantID[:]) >= 0 {
			return errors.New("invalid or unsorted tool rights grant ID")
		}
		if err := checkToolRightsOperations(g.Operations, ""); err != nil {
			if !errors.Is(err, ErrUnsupportedToolRights) {
				return err
			}
			unsupported = err
		}
	}
	return unsupported
}

func (p RuntimeGrantRevokedV2) Encode() (json.RawMessage, error) {
	return encodeToolRightsPayload(TypeRuntimeGrantRevoked, p, p.check())
}

func DecodeRuntimeGrantRevokedV2(js json.RawMessage) (RuntimeGrantRevokedV2, error) {
	var p RuntimeGrantRevokedV2
	err := decodeToolRightsPayload(TypeRuntimeGrantRevoked, js, func(m *members) error {
		validationClosed(m, "expected_authority_version", "authority_version", "agent_id", "grants")
		p.ExpectedAuthorityVersion = m.nat("expected_authority_version", true)
		p.AuthorityVersion = m.nat("authority_version", true)
		p.AgentID = m.id("agent_id")
		p.Grants = readScopedObjects(m, "grants", func(b *members) ToolRightsMask {
			validationClosed(b, "grant_id", "operations")
			return ToolRightsMask{GrantID: b.id("grant_id"), Operations: readScopedStrings(b, "operations")}
		})
		return p.check()
	})
	if err != nil {
		return RuntimeGrantRevokedV2{}, err
	}
	return p, nil
}

func (p ToolRightsSubmission) check() error {
	if p.Schema != 15 || p.Actor != "owner" || !isV7(p.AgentID) || !scopedToken(p.Action) || !scopedToken(p.Right) ||
		p.WorkspaceID != (uuid.UUID{}) && !isV7(p.WorkspaceID) {
		return errors.New("invalid tool rights submission")
	}
	b, ok := toolRightsBundles[p.Right]
	if !ok {
		return ErrUnsupportedToolRights
	}
	if b.region == "search" {
		if (p.Action == "give" || p.Search != (ToolRightsSearch{})) && !isV7(p.Search.RouteID) {
			return errors.New("invalid search route")
		}
	} else if p.Search != (ToolRightsSearch{}) {
		return errors.New("search selector outside search submission")
	}
	if b.region == "folder" {
		if p.WorkspaceID != (uuid.UUID{}) || p.Web != (ToolRightsWeb{}) {
			return errors.New("folder submission forbids a workspace or web selector")
		}
		if p.Action == "give" || p.Folder != (ToolRightsFolder{}) {
			if err := p.Folder.check(); err != nil {
				return err
			}
		}
	} else if p.Folder != (ToolRightsFolder{}) {
		return errors.New("folder selector outside folder submission")
	}
	if b.region == "web" {
		if p.WorkspaceID != (uuid.UUID{}) {
			return errors.New("web submission forbids a workspace")
		}
		if p.Action == "give" || p.Web != (ToolRightsWeb{}) {
			if err := p.Web.check(); err != nil {
				return err
			}
		}
	} else if p.Web != (ToolRightsWeb{}) {
		return errors.New("web selector outside web submission")
	}
	if b.region == "service" {
		switch p.Action {
		case "give":
			if err := p.Service.checkPin(p.Right == "service_read"); err != nil {
				return err
			}
		case "take":
			s := p.Service
			if !isV7(s.ServiceID) || s.CatalogueSHA256 != (Digest{}) || s.Action != "" && !validOnlineAction(s.Action) {
				return errors.New("invalid service take")
			}
		}
	} else if p.Service != (ToolRightsService{}) {
		return errors.New("service selector outside service submission")
	}
	if p.Action != "give" && p.Action != "take" {
		return ErrUnsupportedToolRights
	}
	if b.region == "workspace" && p.Action == "give" && p.WorkspaceID == (uuid.UUID{}) ||
		b.region != "workspace" && p.WorkspaceID != (uuid.UUID{}) {
		return errors.New("tool rights submission has wrong workspace presence")
	}
	return nil
}

func (p ToolRightsSubmission) Encode() (json.RawMessage, error) {
	return encodeToolRightsPayload("schema-15 submission", p, p.check())
}

// Digest returns the SHA-256 of the canonical schema-15 submission bytes.
func (p ToolRightsSubmission) Digest() (Digest, error) {
	js, err := p.Encode()
	if err != nil {
		return Digest{}, err
	}
	return Digest(sha256.Sum256(js)), nil
}

func readToolRightsSubmission(m *members) ToolRightsSubmission {
	p := ToolRightsSubmission{Schema: m.nat("schema", true), Actor: m.text("actor"), AgentID: m.id("agent_id"), Action: m.text("action"), Right: m.text("right")}
	if p.Right == "web" {
		validationClosed(m, "schema", "actor", "agent_id", "action", "right", "web")
		if _, ok := m.get("web", false); ok {
			p.Web = graphObject(m, "web", func(b *members) ToolRightsWeb { return readToolRightsWeb(b) })
		}
	} else if b, known := toolRightsBundles[p.Right]; known {
		if b.region == "folder" {
			validationClosed(m, "schema", "actor", "agent_id", "action", "right", "folder")
			if _, ok := m.get("folder", false); ok {
				p.Folder = graphObject(m, "folder", readToolRightsFolder)
			}
		} else if b.region == "search" {
			validationClosed(m, "schema", "actor", "agent_id", "action", "right", "search")
			if _, ok := m.get("search", false); ok {
				p.Search = graphObject(m, "search", func(b *members) ToolRightsSearch {
					validationClosed(b, "route_id")
					return ToolRightsSearch{RouteID: b.id("route_id")}
				})
			}
		} else if b.region == "service" {
			validationClosed(m, "schema", "actor", "agent_id", "action", "right", "service")
			p.Service = graphObject(m, "service", readToolRightsService)
		} else if b.region == "command" {
			validationClosed(m, "schema", "actor", "agent_id", "action", "right")
		} else {
			validationClosed(m, "schema", "actor", "agent_id", "action", "right", "workspace_id")
		}
	}
	p.WorkspaceID, _ = m.optionalID("workspace_id")
	return p
}

func DecodeToolRightsSubmission(js json.RawMessage) (ToolRightsSubmission, error) {
	var p ToolRightsSubmission
	err := decodeToolRightsPayload("schema-15 submission", js, func(m *members) error {
		p = readToolRightsSubmission(m)
		return p.check()
	})
	if err != nil {
		return ToolRightsSubmission{}, err
	}
	return p, nil
}

func (p RuntimeToolRightsReceipt) check() error {
	if !isV7(p.CommandID) || p.SubmissionSHA256 == (Digest{}) || !scopedToken(p.Outcome) || p.AuthorityVersion <= 0 {
		return errors.New("invalid tool rights receipt")
	}
	digest, err := p.Submission.Digest()
	if err != nil {
		return err
	}
	if digest != p.SubmissionSHA256 {
		return errors.New("tool rights receipt differs from its submission")
	}
	if p.Outcome != "applied" {
		return ErrUnsupportedToolRights
	}
	return nil
}

func (p RuntimeToolRightsReceipt) Encode() (json.RawMessage, error) {
	return encodeToolRightsPayload(TypeRuntimeToolRightsReceipt, p, p.check())
}

func DecodeRuntimeToolRightsReceipt(js json.RawMessage) (RuntimeToolRightsReceipt, error) {
	var p RuntimeToolRightsReceipt
	err := decodeToolRightsPayload(TypeRuntimeToolRightsReceipt, js, func(m *members) error {
		validationClosed(m, "command_id", "submission_sha256", "submission", "outcome", "authority_version")
		p = RuntimeToolRightsReceipt{CommandID: m.id("command_id"), SubmissionSHA256: m.digest("submission_sha256"),
			Submission: graphObject(m, "submission", readToolRightsSubmission), Outcome: m.text("outcome"), AuthorityVersion: m.nat("authority_version", true)}
		return p.check()
	})
	if err != nil {
		return RuntimeToolRightsReceipt{}, err
	}
	return p, nil
}
