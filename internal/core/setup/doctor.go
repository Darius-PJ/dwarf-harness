package setup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/agents"
	"github.com/Darius-PJ/dwarf-harness/internal/core/credentials"
	"github.com/Darius-PJ/dwarf-harness/internal/core/gitprocess"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/providers"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

// DoctorReport contains only fixed causes and public identities, never input
// bytes, source locators, paths or arbitrary native error text.
type DoctorReport struct {
	Schema          int             `json:"schema"`
	ColonyID        uuid.UUID       `json:"colony_id,omitzero"`
	ThroughSequence uint64          `json:"through_sequence,omitempty"`
	Status          string          `json:"status"`
	Findings        []DoctorFinding `json:"findings"`
}

type DoctorFinding struct {
	Section      int             `json:"section"`
	TargetKind   string          `json:"target_kind"`
	TargetID     uuid.UUID       `json:"target_id,omitzero"`
	Code         string          `json:"code"`
	Severity     string          `json:"severity"`
	Member       string          `json:"member"`
	FixCommand   string          `json:"fix_command"`
	Prerequisite string          `json:"prerequisite,omitempty"`
	Revision     uint64          `json:"revision,omitempty"`
	RecordSHA256 ledger.Digest   `json:"record_sha256,omitzero"`
	Capacity     *DoctorCapacity `json:"capacity,omitempty"`
	Spend        *DoctorSpend    `json:"spend,omitempty"`
}

type DoctorCapacity struct {
	Limits     *ledger.Capacity              `json:"limits,omitempty"`
	Held       *agents.Exposure              `json:"held,omitempty"`
	Used       *agents.Exposure              `json:"used,omitempty"`
	Available  *agents.Exposure              `json:"available,omitempty"`
	Band       string                        `json:"band,omitempty"`
	Validation *workspace.ValidationCapacity `json:"validation,omitempty"`
}

type DoctorSpend struct {
	Terms         ledger.SpendTerms `json:"terms"`
	Period        string            `json:"period"`
	HeldMicros    string            `json:"held_micros"`
	SettledMicros string            `json:"settled_micros"`
	Available     bool              `json:"available"`
	Warning       bool              `json:"warning"`
	Fenced        bool              `json:"fenced"`
	ObservedUTCNS int64             `json:"observed_utc_ns"`
}

func (r *DoctorReport) add(section int, kind string, id uuid.UUID, code, severity, member, fix string) *DoctorFinding {
	r.Findings = append(r.Findings, DoctorFinding{Section: section, TargetKind: kind, TargetID: id, Code: code, Severity: severity, Member: member, FixCommand: fix})
	return &r.Findings[len(r.Findings)-1]
}
func (r *DoctorReport) blocked(section int, prerequisite string) {
	r.Findings = append(r.Findings, DoctorFinding{Section: section, TargetKind: "colony", TargetID: r.ColonyID, Code: "not_run", Severity: "not_run", Member: "prerequisite", FixCommand: "doctor", Prerequisite: prerequisite})
}
func (r *DoctorReport) finish() {
	r.Status = "sound"
	legacy := len(r.Findings) == 1 && r.Findings[0].Code == "legacy_configuration"
	for section := 1; !legacy && section <= 7; section++ {
		if !slices.ContainsFunc(r.Findings, func(f DoctorFinding) bool { return f.Section == section }) {
			r.blocked(section, "inspection")
		}
	}
	for _, f := range r.Findings {
		if f.Severity != "info" {
			r.Status = "problems"
		}
	}
	slices.SortStableFunc(r.Findings, func(a, b DoctorFinding) int {
		if a.Section != b.Section {
			return a.Section - b.Section
		}
		if n := bytes.Compare(a.TargetID[:], b.TargetID[:]); n != 0 {
			return n
		}
		if a.Code < b.Code {
			return -1
		}
		if a.Code > b.Code {
			return 1
		}
		if a.TargetKind < b.TargetKind {
			return -1
		}
		if a.TargetKind > b.TargetKind {
			return 1
		}
		if a.Member < b.Member {
			return -1
		}
		if a.Member > b.Member {
			return 1
		}
		return 0
	})
}

// DoctorUnavailable is the command-layer entrance for host.Probe outcomes.
// Setup does not import the host, which itself consumes setup configuration.
func DoctorUnavailable(code string) DoctorReport {
	r := DoctorReport{Schema: 1, Findings: []DoctorFinding{}}
	fix := "--colony-dir"
	if code == "host_running" || code == "colony_in_use" {
		fix = "--shutdown"
	}
	r.add(1, "colony", uuid.UUID{}, code, "error", "colony_dir", fix)
	for section := 2; section <= 7; section++ {
		r.blocked(section, code)
	}
	r.finish()
	return r
}

// Doctor holds the existing colony lock and inspects the verified prefix. It
// never opens a mutating service, starts a loop, repairs state or admits work.
func Doctor(ctx context.Context, directory string, observed time.Time) (report DoctorReport) {
	report = DoctorReport{Schema: 1, Findings: []DoctorFinding{}}
	defer report.finish()
	store, recovery, err := ledgerstore.InspectColony(directory, ledger.Defined())
	if err != nil {
		code, fix := doctorStorageCause(err)
		report.add(1, "colony", uuid.UUID{}, code, "error", "colony_dir", fix)
		for section := 2; section <= 7; section++ {
			report.blocked(section, code)
		}
		return
	}
	defer func() {
		if store.Close() != nil {
			report.add(1, "colony", report.ColonyID, "inspection_close_failed", "error", "lock", "doctor")
		}
	}()
	report.ColonyID, report.ThroughSequence = store.Colony(), store.Durable()
	state, err := Load(ctx, store)
	configurationReady := err == nil && state.Managed
	if err != nil {
		report.add(1, "colony", report.ColonyID, "setup_integrity", "error", "setup", "doctor")
		state = State{ColonyID: report.ColonyID, ThroughSequence: report.ThroughSequence}
	} else if !state.Managed {
		if state.ThroughSequence != 0 {
			report.add(1, "colony", report.ColonyID, "legacy_configuration", "error", "configuration", "--settings")
			return
		}
		report.add(1, "colony", report.ColonyID, "creation_incomplete", "error", "configuration", "colony create --apply --approve")
	} else {
		report.add(1, "colony", report.ColonyID, "colony_verified", "info", "setup", "doctor")
		doctorWitnesses(&report, state)
	}
	if recovery.TruncatedBytes != 0 {
		report.add(1, "colony", report.ColonyID, "startup_recovery_required", "error", "log", "--host --no-terminal")
	}
	ws, err := workspace.InspectState(ctx, store, directory)
	if err != nil {
		report.add(2, "colony", report.ColonyID, "workspace_integrity", "error", "workspaces", "workspace inputs")
		report.blocked(3, "workspace_integrity")
	} else {
		doctorWorkspaces(ctx, &report, ws, directory)
		doctorChecks(ctx, &report, store, ws)
	}
	inspection, recoveryAgents, err := agents.Inspect(ctx, store, directory, agents.DefaultLimits())
	if err != nil {
		report.add(4, "colony", report.ColonyID, "private_integrity", "error", "agents", "doctor")
		for section := 5; section <= 7; section++ {
			report.blocked(section, "private_integrity")
		}
		return
	}
	defer func() {
		if inspection.Close() != nil {
			report.add(4, "colony", report.ColonyID, "inspection_close_failed", "error", "agents", "doctor")
		}
	}()
	snapshot, err := inspection.OwnerSetupSnapshot(ctx)
	if err != nil {
		report.add(4, "colony", report.ColonyID, "agent_state_unavailable", "error", "agents", "doctor")
		for section := 5; section <= 7; section++ {
			report.blocked(section, "agent_state_unavailable")
		}
		return
	}
	for _, issue := range recoveryAgents.Issues {
		report.add(4, "context", issue.ContextID, "private_integrity", "error", "private", "doctor")
	}
	if len(recoveryAgents.PendingWork) != 0 || len(recoveryAgents.PendingLoops) != 0 {
		report.add(4, "colony", report.ColonyID, "startup_recovery_required", "error", "work", "--host --no-terminal")
	}
	doctorContexts(ctx, &report, state, inspection, snapshot, configurationReady)
	doctorRoutes(ctx, &report, state, snapshot, observed)
	doctorAuthority(ctx, &report, state, inspection, snapshot)
	if !configurationReady {
		report.blocked(7, "managed_configuration")
	} else if len(state.Contexts) == 0 {
		report.add(7, "colony", report.ColonyID, "setup_required", "error", "contexts", "agent create")
	} else {
		report.add(7, "colony", report.ColonyID, "startup_prerequisites_checked", "info", "contexts", "doctor")
	}
	if runtime.GOOS != "windows" {
		report.add(7, "colony", report.ColonyID, "process_proof_unsupported", "info", "process_proof", "doctor")
	}
	if configurationReady {
		doctorValidationCapacity(ctx, &report, store, state)
	}
	return
}

func doctorValidationCapacity(ctx context.Context, report *DoctorReport, store setupReader, state State) {
	if state.Startup == nil {
		report.add(7, "colony", report.ColonyID, "validation_disabled", "info", "validation_capacity", "startup set")
		return
	}
	body, err := store.ReadBody(ctx, state.Startup.SettingsSHA256)
	if err != nil || int64(len(body)) != state.Startup.SettingsBytes || ledger.Digest(sha256.Sum256(body)) != state.Startup.SettingsSHA256 {
		report.add(7, "colony", report.ColonyID, "validation_capacity_invalid", "error", "settings_file", "startup set")
		return
	}
	settings, err := DecodeHostSettings(body)
	if err != nil {
		member := "validation_capacity"
		var failure *Failure
		if errors.As(err, &failure) && failure.Path != "" {
			member = failure.Path
		}
		report.add(7, "colony", report.ColonyID, "validation_capacity_invalid", "error", member, "startup set")
		return
	}
	finding := report.add(7, "colony", report.ColonyID, "validation_capacity_configured", "info", "validation_capacity", "doctor")
	finding.Revision = uint64(state.StartupRevision)
	finding.Capacity = &DoctorCapacity{Validation: settings.ValidationCapacity}
}

func doctorStorageCause(err error) (string, string) {
	switch {
	case errors.Is(err, ledgerstore.ErrLocked):
		return "colony_in_use", "--shutdown"
	case errors.Is(err, ledgerstore.ErrLockMissing):
		return "colony_lock_missing", "--host --no-terminal"
	case errors.Is(err, ledgerstore.ErrNotColony):
		return "colony_missing", "colony create"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "inspection_interrupted", "doctor"
	default:
		return "storage_integrity", "doctor"
	}
}

func doctorWorkspaces(ctx context.Context, report *DoctorReport, inspection *workspace.Inspection, directory string) {
	workspaces, err := inspection.ListWorkspaces()
	if err != nil {
		report.add(2, "colony", report.ColonyID, "workspace_integrity", "error", "workspaces", "doctor")
		return
	}
	if len(workspaces) == 0 {
		report.add(2, "colony", report.ColonyID, "workspace_missing", "error", "workspaces", "workspace register")
	}
	for _, w := range workspaces {
		pinned, err := inspection.RegisteredInputs(w.ID)
		if err != nil {
			report.add(2, "workspace", w.ID, "workspace_inputs_unavailable", "error", "inputs", "workspace inputs")
			continue
		}
		current, err := workspace.Inspect(ctx, w.CommonDir)
		if err != nil {
			report.add(2, "workspace", w.ID, "workspace_unavailable", "error", "repository", "workspace inputs")
			continue
		}
		if !reflect.DeepEqual(current, pinned) {
			report.add(2, "workspace", w.ID, "stale_proposal", "error", "inputs", "workspace inputs")
			continue
		}
		report.add(2, "workspace", w.ID, "workspace_verified", "info", "inputs", "doctor").Revision = uint64(w.Revision)
	}
	if _, err := gitprocess.InspectFences(ctx, filepath.Join(directory, "workspaces", "processes")); err != nil {
		report.add(2, "colony", report.ColonyID, "process_recovery_required", "error", "processes", "--host --no-terminal")
	}
}

func doctorChecks(ctx context.Context, report *DoctorReport, store setupReader, inspection *workspace.Inspection) {
	active, err := inspection.ActivePolicy(ctx)
	if err != nil {
		report.add(3, "colony", report.ColonyID, "checks_missing", "error", "active_policy", "checks set")
	} else {
		report.add(3, "colony", report.ColonyID, "activation_active", "info", "active_policy", "checks set").RecordSHA256 = active.RecordHash
		doctorCheckTarget(ctx, report, store, active.Target)
		workspaces, err := inspection.ListWorkspaces()
		if err != nil {
			report.add(3, "colony", report.ColonyID, "workspace_integrity", "error", "workspaces", "doctor")
		}
		for _, w := range workspaces {
			if !slices.ContainsFunc(active.Target.WorkspacePolicies, func(p ledger.WorkspacePolicy) bool { return p.WorkspaceID == w.ID }) {
				report.add(3, "workspace", w.ID, "checks_missing", "error", "required", "checks set")
			}
		}
	}
	for _, pending := range inspection.Activations() {
		if pending.State != "pending" {
			continue
		}
		report.add(3, "activation", pending.RequestID, "activation_pending", "error", "activation", "doctor").Revision = pending.Revision
		target, err := inspection.ActivationTarget(pending.RequestID)
		if err != nil {
			report.add(3, "activation", pending.RequestID, "check_artifact_invalid", "error", "target", "checks set")
			continue
		}
		doctorCheckTarget(ctx, report, store, target)
	}
	for _, id := range inspection.RecoveryPending() {
		report.add(3, "workspace", id, "finalization_recovery_required", "error", "finalization", "--host --no-terminal")
	}
}

func doctorCheckTarget(ctx context.Context, report *DoctorReport, store setupReader, target workspace.ActivationTarget) {
	bodies := map[ledger.Digest][]byte{}
	incomplete := false
	read := func(digest ledger.Digest, id uuid.UUID, member string) []byte {
		if body, ok := bodies[digest]; ok {
			return body
		}
		body, err := store.ReadBody(ctx, digest)
		if err != nil || ledger.Digest(sha256.Sum256(body)) != digest {
			code := "check_artifact_invalid"
			var unavailable *ledgerstore.BodyUnavailableError
			if errors.Is(err, ledgerstore.ErrBodyMissing) || errors.As(err, &unavailable) {
				code = "check_body_missing"
			}
			report.add(3, "workspace", id, code, "error", member, "checks set")
			incomplete = true
			return nil
		}
		bodies[digest] = body
		return body
	}
	read(target.FieldLawSHA256, uuid.UUID{}, "field_law")
	read(target.ValidationPolicyHash, uuid.UUID{}, "validation_policy")
	for _, p := range target.WorkspacePolicies {
		checkBody := read(p.CheckPolicyHash, p.WorkspaceID, "checks")
		if checkBody == nil {
			continue
		}
		checks, _, err := ledger.LoadWorkspaceChecks(checkBody)
		if err != nil {
			code := "check_artifact_invalid"
			if errors.Is(err, ledger.ErrUnsupportedValidation) {
				code = "check_adapter_unsupported"
			}
			report.add(3, "workspace", p.WorkspaceID, code, "error", "checks", "checks set")
			incomplete = true
			continue
		}
		environmentBody := read(p.EnvironmentPolicyHash, p.WorkspaceID, "environment")
		if environmentBody == nil {
			continue
		}
		env, _, err := ledger.LoadEnvironmentPolicy(environmentBody)
		if err != nil {
			code := "check_artifact_invalid"
			if errors.Is(err, ledger.ErrUnsupportedValidation) {
				code = "check_adapter_unsupported"
			}
			report.add(3, "workspace", p.WorkspaceID, code, "error", "environment", "checks set")
			incomplete = true
			continue
		}
		if len(checks.Required) == 0 {
			report.add(3, "workspace", p.WorkspaceID, "checks_missing", "error", "required", "checks set")
		}
		for _, check := range checks.Checks {
			for _, file := range check.DefiningFiles {
				read(file.SHA256, p.WorkspaceID, "defining_files")
			}
			read(check.Canary.TemplateSHA256, p.WorkspaceID, "canary")
		}
		for _, e := range env.Environments {
			read(e.ToolchainManifestSHA256, p.WorkspaceID, "toolchain_manifest")
			read(e.DependencyManifestSHA256, p.WorkspaceID, "dependency_manifest")
			for _, lock := range e.LockFiles {
				read(lock.SHA256, p.WorkspaceID, "lock_files")
			}
		}
	}
	if incomplete {
		return
	}
	args := checksActivationArguments{FieldLawSHA256: target.FieldLawSHA256, ValidationPolicyHash: target.ValidationPolicyHash, WorkspacePolicies: target.WorkspacePolicies}
	if err := validateChecksArtifacts(args, bodies); err != nil {
		var failure *Failure
		if errors.As(err, &failure) {
			report.add(3, failure.Target.Kind, failure.Target.ID, failure.Code, "error", failure.Path, "checks set")
		} else {
			report.add(3, "colony", report.ColonyID, "check_artifact_invalid", "error", "artifacts", "checks set")
		}
	} else {
		for _, p := range target.WorkspacePolicies {
			report.add(3, "workspace", p.WorkspaceID, "checks_verified", "info", "required", "doctor")
		}
	}
}

func doctorContexts(ctx context.Context, report *DoctorReport, state State, inspection *agents.Inspection, snapshot agents.SetupSnapshot, configurationReady bool) {
	seen := map[uuid.UUID]bool{}
	for _, identity := range snapshot.Contexts {
		if !seen[identity.AgentID] {
			seen[identity.AgentID] = true
			private, err := inspection.Snapshot(ctx, agents.ReadBinding{Binding: identity.Binding, Scope: "agent"})
			if err != nil || len(private.Issues) != 0 {
				report.add(4, "agent", identity.AgentID, "private_integrity", "error", "instructions", "doctor")
			} else {
				report.add(4, "agent", identity.AgentID, "agent_verified", "info", "private", "doctor")
			}
			eligibility, err := inspection.Eligibility(ctx, identity.AgentID)
			if err != nil || eligibility != "eligible" {
				report.add(4, "agent", identity.AgentID, "agent_ineligible", "error", "eligibility", "--host --no-terminal")
			}
		}
		private, err := inspection.Snapshot(ctx, agents.ReadBinding{Binding: identity.Binding, Scope: "context"})
		if err != nil || len(private.Issues) != 0 {
			report.add(4, "context", identity.ContextID, "private_integrity", "error", "private", "doctor")
		}
		if !configurationReady {
			continue
		}
		c, ok := state.contexts[identity.ContextID]
		if !ok {
			fix := "context create --apply --approve"
			if identity.General {
				fix = "agent create --apply --approve"
			}
			report.add(1, "context", identity.ContextID, "native_not_applied", "error", "setup_receipt", fix)
			report.add(4, "context", identity.ContextID, "setup_required", "error", "configuration", "context configure")
			continue
		}
		if err := agents.ValidateSetupTemplate(LoopSetting(identity.Binding, c.Settings)); err != nil {
			report.add(4, "context", identity.ContextID, "context_invalid", "error", "configuration", "context configure")
			continue
		}
		if err := state.contextChange(Target{Kind: "context", ID: c.ContextID, AgentID: c.AgentID}, c.Settings); err != nil {
			var failure *Failure
			if errors.As(err, &failure) {
				report.add(4, "context", c.ContextID, failure.Code, "error", "configuration", "context create")
			} else {
				report.add(4, "context", c.ContextID, "context_invalid", "error", "configuration", "context configure")
			}
		}
		if task := c.Settings.TaskBinding; task != nil {
			view, err := inspection.TaskStatus(ctx, agents.TaskLookup{TaskID: task.TaskID})
			if err != nil || view.Task.Assignment == nil || view.Task.Assignment.AssignmentID != task.AssignmentID || view.Task.Assignment.Generation != task.Generation || view.Task.Assignment.Assignee != (ledger.Binding{AgentID: c.AgentID, ContextID: c.ContextID}) {
				report.add(4, "context", c.ContextID, "task_binding_invalid", "error", "task_binding", "task create")
			} else if view.Task.State == "waiting" && view.Readiness == "ready" {
				report.add(4, "context", c.ContextID, "task_not_started", "error", "task_readiness", "task start")
			} else if view.Task.State != "active" {
				code, fix := "task_not_ready", "context create"
				switch view.Reason {
				case "task.start_denied", "turn.start_denied":
					code, fix = "grant_missing", "grant issue"
				case "capacity_unconfigured", "capacity_disabled", "local_units", "turn_capacity":
					code, fix = "capacity_insufficient", "capacity set"
				case "eligibility_held":
					code, fix = "agent_ineligible", "--host --no-terminal"
				}
				if view.Readiness == "ready_queued" {
					code, fix = "capacity_insufficient", "capacity set"
				}
				report.add(4, "context", c.ContextID, code, "error", "task_readiness", fix)
			}
		}
		if identity.Busy {
			report.add(4, "context", identity.ContextID, "context_recovery_required", "error", "work", "--host --no-terminal")
		}
		report.add(4, "context", identity.ContextID, "context_verified", "info", "configuration", "doctor")
	}
	if !configurationReady {
		report.blocked(4, "managed_configuration")
	} else if len(snapshot.Contexts) == 0 {
		report.add(4, "colony", state.ColonyID, "setup_required", "error", "contexts", "agent create")
	}
}

func doctorRoutes(ctx context.Context, report *DoctorReport, state State, snapshot agents.SetupSnapshot, observed time.Time) {
	type sourceKey struct{ kind, locator string }
	resolved := map[sourceKey]error{}
	available := map[uuid.UUID]map[string]bool{}
	for _, credential := range snapshot.Credentials {
		key := sourceKey{credential.SourceKind, credential.SourceLocator}
		err, seen := resolved[key]
		if !seen {
			var source credentials.Source
			switch key.kind {
			case "environment":
				source = credentials.Environment(key.locator)
			case "windows_credential_manager":
				source = credentials.Native(key.locator)
			default:
				err = credentials.ErrUnavailable
			}
			if source != nil {
				secret, e := source.Bind()
				err = e
				if secret != nil {
					secret.Release()
				}
			}
			resolved[key] = err
		}
		if err != nil {
			code := "credential_invalid"
			if errors.Is(err, credentials.ErrMissing) {
				code = "credential_missing"
			}
			if errors.Is(err, credentials.ErrUnavailable) {
				code = "credential_unsupported"
			}
			report.add(5, "credential", credential.ScopeID, code, "error", "source", "credential bind")
			continue
		}
		if available[credential.ScopeID] == nil {
			available[credential.ScopeID] = map[string]bool{}
		}
		available[credential.ScopeID][credential.Provider] = true
		report.add(5, "credential", credential.ScopeID, "credential_available", "info", "source", "doctor")
	}
	for id, route := range snapshot.Routes {
		raw, err := json.Marshal(route.Profile)
		var profile providers.Profile
		if err == nil {
			profile, err = providers.ParseProfile(raw)
		}
		if err == nil {
			err = profile.Current(observed.UnixNano())
		}
		if err != nil {
			code := "profile_invalid"
			if errors.Is(err, providers.ErrExpired) {
				code = "profile_expired"
			}
			report.add(5, "route", id, code, "error", "profile", "route set")
		}
		if snapshot.RetiredSearchRoutes[id] {
			report.add(5, "route", id, "profile_retired", "error", "profile", "route set")
		}
		if !route.Enabled {
			report.add(5, "route", id, "route_disabled", "error", "enabled", "route set")
		}
		if !available[route.CredentialScopeID][route.Profile.Provider] {
			report.add(5, "credential", route.CredentialScopeID, "credential_missing", "error", "source", "credential bind")
		}
		report.add(5, "route", id, "route_inspected", "info", "profile", "doctor").Revision = uint64(route.Version)
	}
	for _, c := range state.Contexts {
		route, ok := snapshot.Routes[c.Settings.RouteID]
		if !ok {
			report.add(5, "context", c.ContextID, "route_missing", "error", "route_id", "route set")
			continue
		}
		if route.Version != c.Settings.ExpectedRouteVersion {
			report.add(5, "context", c.ContextID, "route_revision", "error", "expected_route_version", "context configure")
		}
		if route.Profile.UsageSchema == providers.OpenAISearchSchema || route.CredentialScopeID != c.Settings.CredentialScopeID || c.Settings.MaxOutputTokens > route.Profile.OutputMax {
			report.add(5, "context", c.ContextID, "route_invalid", "error", "route_id", "context configure")
		}
	}
	if len(snapshot.Routes) == 0 {
		report.add(5, "colony", report.ColonyID, "route_missing", "error", "routes", "route set")
	}
}

func doctorAuthority(ctx context.Context, report *DoctorReport, state State, inspection *agents.Inspection, snapshot agents.SetupSnapshot) {
	grants, err := inspection.Grants(ctx)
	if err != nil {
		report.add(6, "colony", report.ColonyID, "grant_state_unavailable", "error", "grants", "doctor")
	}
	for _, grant := range grants {
		if grant.Current {
			id := grant.Grant.GrantID
			if grant.AgentGrant != nil {
				id = grant.AgentGrant.GrantID
			}
			report.add(6, "grant", id, "grant_current", "info", "authority", "doctor")
		}
	}
	capacityScopes := map[ledger.ScopeKey]bool{{Kind: "colony"}: true}
	paidScopes := map[ledger.PaidScope]bool{{Kind: "colony"}: true}
	for scope := range snapshot.CapacityVersions {
		if scope.Kind != "colony" {
			capacityScopes[scope] = false
		}
	}
	for scope := range snapshot.SpendVersions {
		paidScopes[scope] = true
	}
	for _, c := range state.Contexts {
		capacityScopes[ledger.ScopeKey{Kind: "agent", ID: c.AgentID}] = true
		paidScopes[ledger.PaidScope{Kind: "agent", ID: c.AgentID}] = true
		paidScopes[ledger.PaidScope{Kind: "credential", ID: c.Settings.CredentialScopeID}] = true
		binding := ledger.Binding{AgentID: c.AgentID, ContextID: c.ContextID}
		doctorPrivateGrants(ctx, report, inspection, binding)
		for _, operation := range []string{"turn.start", "private.write", "model.call"} {
			target := ledger.Resource{Kind: "context", Binding: binding, Scope: "context", Slots: []string{}}
			if operation == "private.write" {
				target.Slots = []string{"continuation", "handoff", "memory", "transcript"}
			}
			if operation == "model.call" {
				target = ledger.Resource{Kind: "external", ResourceKey: "paid-route/" + c.Settings.RouteID.String()}
			}
			grant, err := inspection.SetupGrant(ctx, agents.Binding{AgentID: c.AgentID, ContextID: c.ContextID}, operation, []ledger.Resource{target}, 0)
			if err != nil {
				report.add(6, "context", c.ContextID, "grant_missing", "error", operation, "grant issue")
				continue
			}
			if operation == "turn.start" {
				if err := inspection.SetupCapacity(ctx, LoopSetting(agents.Binding{AgentID: c.AgentID, ContextID: c.ContextID}, c.Settings), grant.Grant.GrantID); err != nil {
					report.add(6, "context", c.ContextID, "capacity_insufficient", "error", "turn_policy", "capacity set")
				}
			}
			if operation == "model.call" {
				paidScopes[ledger.PaidScope{Kind: "grant", ID: grant.Grant.GrantID}] = true
				for _, parent := range grant.Ancestors {
					paidScopes[ledger.PaidScope{Kind: "grant", ID: parent.GrantID}] = true
				}
			}
		}
	}
	for _, route := range snapshot.Routes {
		paidScopes[ledger.PaidScope{Kind: "credential", ID: route.CredentialScopeID}] = true
	}
	for scope, required := range capacityScopes {
		view, err := inspection.CapacityStatus(ctx, agents.CapacityLookup{Scope: scope})
		code, severity, fix := "capacity_configured", "info", "doctor"
		if err != nil || !view.Configured || required && (view.Limits.TurnSlots <= 0 || view.Limits.BufferBytes <= 0) {
			code, severity, fix = "capacity_missing", "error", "capacity set"
		}
		finding := report.add(6, scope.Kind, scope.ID, code, severity, "capacity", fix)
		if err == nil && view.Configured {
			finding.Revision = uint64(view.Version)
			finding.Capacity = &DoctorCapacity{Limits: &view.Limits, Held: &view.Held, Used: &view.Used, Available: view.Available, Band: view.Band}
		}
	}
	period := ""
	for scope := range paidScopes {
		view, err := inspection.PaidBudgetStatus(ctx, agents.PaidBudgetLookup{Scope: scope})
		if err != nil || view.Terms == nil {
			report.add(6, scope.Kind, scope.ID, "spend_ceiling_missing", "error", "spend", "spend set")
			continue
		}
		if period == "" {
			period = view.Terms.PeriodKind
		} else if period != view.Terms.PeriodKind {
			report.add(6, scope.Kind, scope.ID, "spend_period_mismatch", "error", "period_kind", "spend set")
		}
		if !view.Terms.Enabled {
			report.add(6, scope.Kind, scope.ID, "spend_disabled", "error", "enabled", "spend set")
		}
		if view.Fenced {
			report.add(6, scope.Kind, scope.ID, "paid_recovery_required", "error", "exposure", "--host --no-terminal")
		}
		finding := report.add(6, scope.Kind, scope.ID, "spend_configured", "info", "spend", "doctor")
		finding.Revision = uint64(view.Version)
		finding.Spend = &DoctorSpend{Terms: *view.Terms, Period: view.Period, HeldMicros: view.HeldMicros, SettledMicros: view.SettledMicros, Available: view.Available, Warning: view.Warning, Fenced: view.Fenced, ObservedUTCNS: view.ObservedUTCNS}
	}
	pending, err := inspection.PendingPaid(ctx)
	if err != nil {
		report.add(6, "colony", report.ColonyID, "paid_state_unavailable", "error", "paid", "doctor")
	}
	for _, attempt := range pending {
		report.add(6, "attempt", attempt.Admission.AttemptID, "paid_recovery_required", "error", "exposure", "--host --no-terminal")
	}
}

func doctorWitnesses(report *DoctorReport, state State) {
	receipts := state.Receipts()
	for _, receipt := range receipts {
		if receipt.Operation != "workspace.register" && receipt.Operation != "workspace.inputs" {
			continue
		}
		if _, ok := state.workspaceRegistrations[receipt.Target.ID]; !ok {
			report.add(1, "workspace", receipt.Target.ID, "native_not_applied", "error", "workspace", "workspace register --apply --approve")
		}
	}
	for id, native := range state.workspaces {
		if !slices.ContainsFunc(receipts, func(r Receipt) bool {
			return (r.Operation == "workspace.register" || r.Operation == "workspace.inputs") && r.Target.ID == id && r.Revision == native.Revision
		}) {
			fix := "workspace inputs --apply --approve"
			if native.Revision == 1 {
				fix = "workspace register --apply --approve"
			}
			report.add(1, "workspace", id, "native_not_applied", "error", "setup_receipt", fix)
		}
	}
	for _, c := range state.Contexts {
		native, ok := state.nativeContexts[c.ContextID]
		if !ok || native.agent != c.AgentID {
			report.add(1, "context", c.ContextID, "native_not_applied", "error", "native_context", "context create --apply --approve")
		}
	}
	covers := func(published, requested bodyWitness) bool {
		return requested.Sequence > published.Sequence && len(requested.Bodies) != 0 && !slices.ContainsFunc(requested.Bodies, func(d ledger.Digest) bool { return !slices.Contains(published.Bodies, d) })
	}
	for _, published := range state.checksPublished {
		if !slices.ContainsFunc(state.activationRequests, func(request bodyWitness) bool { return covers(published, request) }) {
			report.add(1, "colony", state.ColonyID, "native_not_applied", "error", "activation", "checks set --apply --approve")
		}
	}
	for _, requested := range state.activationRequests {
		if !slices.ContainsFunc(state.checksPublished, func(published bodyWitness) bool { return covers(published, requested) }) {
			report.add(1, "colony", state.ColonyID, "check_publication_missing", "error", "checks_publication", "checks set")
		}
	}
}

func doctorPrivateGrants(ctx context.Context, report *DoctorReport, inspection *agents.Inspection, binding ledger.Binding) {
	native := agents.Binding{AgentID: binding.AgentID, ContextID: binding.ContextID}
	for _, scope := range []string{"agent", "context"} {
		view, err := inspection.Snapshot(ctx, agents.ReadBinding{Binding: native, Scope: scope})
		if err != nil {
			report.add(6, "context", binding.ContextID, "private_integrity", "error", scope, "doctor")
			continue
		}
		slots := []string{"instructions", "memory"}
		if scope == "context" {
			slots = []string{"memory", "handoff", "transcript"}
		}
		for _, slot := range slots {
			head, exists := view.Heads[slot]
			if !exists || head.SHA256 == (ledger.Digest{}) {
				continue
			}
			target := ledger.Resource{Kind: "context", Binding: binding, Scope: scope, Slots: []string{slot}}
			if _, err := inspection.SetupGrant(ctx, native, "private.read", []ledger.Resource{target}, head.Bytes); err != nil {
				report.add(6, "context", binding.ContextID, "grant_missing", "error", scope+"."+slot, "grant issue")
			}
		}
	}
}
