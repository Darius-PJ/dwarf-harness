package ledger

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"slices"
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
}

// ToolRightsBundle returns the region kind and a fresh, sorted operation
// list for an F3-160 right. An unknown right has no bundle.
func ToolRightsBundle(right string) (region string, operations []string, ok bool) {
	b, ok := toolRightsBundles[right]
	return b.region, slices.Clone(b.operations), ok
}

type ToolRightsGrantee struct {
	Scope   string    `json:"scope"`
	AgentID uuid.UUID `json:"agent_id"`
}

type ToolRightsRegion struct {
	Kind        string    `json:"kind"`
	WorkspaceID uuid.UUID `json:"workspace_id,omitzero"`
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
// take without WorkspaceID applies across projects.
type ToolRightsSubmission struct {
	Schema      int64     `json:"schema"`
	Actor       string    `json:"actor"`
	AgentID     uuid.UUID `json:"agent_id"`
	Action      string    `json:"action"`
	Right       string    `json:"right"`
	WorkspaceID uuid.UUID `json:"workspace_id,omitzero"`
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
	}
	if err := checkToolRightsOperations(p.Operations, region); err != nil {
		return err
	}
	if p.Grantee.Scope != "agent" || region == "" {
		return ErrUnsupportedToolRights
	}
	return nil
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
			if r.known() {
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
	if !ok || p.Action != "give" && p.Action != "take" {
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
	if _, known := toolRightsBundles[p.Right]; known {
		validationClosed(m, "schema", "actor", "agent_id", "action", "right", "workspace_id")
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
