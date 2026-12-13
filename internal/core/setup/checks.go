package setup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/law"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/validation"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

type ChecksWorkspaceInput struct {
	WorkspaceID     uuid.UUID `json:"workspace_id"`
	ChecksFile      string    `json:"checks_file"`
	EnvironmentFile string    `json:"environment_file"`
	DefiningRoot    string    `json:"defining_root"`
	ManifestFiles   []string  `json:"manifest_files"`
}

type ChecksSchedule struct {
	Mode      string `json:"mode"`
	NotBefore string `json:"not_before,omitempty"`
}

type ChecksReplacement struct {
	RequestID uuid.UUID `json:"request_id"`
	Revision  uint64    `json:"revision"`
}

type ChecksInput struct {
	FieldLawFile         string                 `json:"field_law_file"`
	ValidationPolicyFile string                 `json:"validation_policy_file"`
	Workspaces           []ChecksWorkspaceInput `json:"workspaces"`
	RemoveWorkspaces     []uuid.UUID            `json:"remove_workspaces,omitempty"`
	ExpectedActiveHash   ledger.Digest          `json:"expected_active_hash,omitzero"`
	Schedule             ChecksSchedule         `json:"schedule"`
	Replace              *ChecksReplacement     `json:"replace,omitempty"`
}

type checksActivationArguments struct {
	OwnerApprovalID      uuid.UUID                `json:"owner_approval_id"`
	FieldLawSHA256       ledger.Digest            `json:"field_law_sha256"`
	ValidationPolicyHash ledger.Digest            `json:"validation_policy_hash"`
	WorkspacePolicies    []ledger.WorkspacePolicy `json:"workspace_policies"`
	ExpectedActiveHash   ledger.Digest            `json:"expected_active_hash,omitzero"`
	Schedule             ChecksSchedule           `json:"schedule"`
	Replace              *ChecksReplacement       `json:"replace,omitempty"`
}

func (a checksActivationArguments) target() workspace.ActivationTarget {
	return workspace.ActivationTarget{FieldLawSHA256: a.FieldLawSHA256, ValidationPolicyHash: a.ValidationPolicyHash, WorkspacePolicies: a.WorkspacePolicies}
}

func checksFailure(code, member string, id uuid.UUID, cause error) error {
	return &Failure{Code: code, Operation: "checks set", Target: Target{Kind: "workspace", ID: id}, Path: member, FixCommand: "checks set --input --review-out", cause: cause}
}

func reviewChecks(ctx context.Context, services Services, state State, raw []byte, doc *ReviewDocument) error {
	var input ChecksInput
	if err := decode(raw, &input); err != nil {
		return err
	}
	if services.Workspace == nil {
		return checksFailure("checks_missing", "workspaces", uuid.UUID{}, nil)
	}
	active, err := services.Workspace.ActivePolicy(ctx, ledger.ActorOwner)
	if err != nil && !noActivePolicy(err) {
		return err
	}
	if active.RecordHash != input.ExpectedActiveHash {
		return checksFailure("stale_revision", "expected_active_hash", uuid.UUID{}, workspace.ErrRevision)
	}
	args := checksActivationArguments{OwnerApprovalID: uuid.NewV7(), ExpectedActiveHash: input.ExpectedActiveHash, Schedule: input.Schedule, Replace: input.Replace, WorkspacePolicies: []ledger.WorkspacePolicy{}}
	bodies := map[ledger.Digest][]byte{}
	manifestPaths := map[ledger.Digest]string{}
	add := func(data []byte) ledger.Digest { d := ledger.Digest(sha256.Sum256(data)); bodies[d] = data; return d }
	read := func(path, member string, id uuid.UUID, limit int64) ([]byte, error) {
		body, err := readCheckFile(path, limit)
		if err != nil {
			return nil, checksFailure("check_artifact_invalid", member, id, err)
		}
		return body, nil
	}
	field, err := read(input.FieldLawFile, "field_law_file", uuid.UUID{}, ledgerstore.MaxBodyBytes)
	if err != nil {
		return err
	}
	if _, err := law.Load(field, law.StandardV1()); err != nil {
		return checksFailure("check_artifact_invalid", "field_law_file", uuid.UUID{}, err)
	}
	policy, err := read(input.ValidationPolicyFile, "validation_policy_file", uuid.UUID{}, ledgerstore.MaxBodyBytes)
	if err != nil {
		return err
	}
	if _, err := law.LoadValidationPolicy(policy, law.StandardV1()); err != nil {
		return checksFailure("check_artifact_invalid", "validation_policy_file", uuid.UUID{}, err)
	}
	args.FieldLawSHA256, args.ValidationPolicyHash = add(field), add(policy)
	ids := map[uuid.UUID]bool{}
	for _, w := range input.Workspaces {
		if _, ok := state.workspaceRegistrations[w.WorkspaceID]; !ok || ids[w.WorkspaceID] {
			return checksFailure("check_artifact_invalid", "workspaces.workspace_id", w.WorkspaceID, nil)
		}
		ids[w.WorkspaceID] = true
		checkRaw, err := read(w.ChecksFile, "workspaces.checks_file", w.WorkspaceID, ledger.MaxRecordBytes)
		if err != nil {
			return err
		}
		checks, checkHash, err := ledger.LoadWorkspaceChecks(checkRaw)
		if errors.Is(err, ledger.ErrUnsupportedValidation) {
			return checksFailure("check_adapter_unsupported", "workspaces.checks_file", w.WorkspaceID, err)
		}
		if err != nil || checks.WorkspaceID != w.WorkspaceID {
			return checksFailure("check_artifact_invalid", "workspaces.checks_file", w.WorkspaceID, err)
		}
		envRaw, err := read(w.EnvironmentFile, "workspaces.environment_file", w.WorkspaceID, ledger.MaxRecordBytes)
		if err != nil {
			return err
		}
		environments, envHash, err := ledger.LoadEnvironmentPolicy(envRaw)
		if errors.Is(err, ledger.ErrUnsupportedValidation) {
			return checksFailure("check_adapter_unsupported", "workspaces.environment_file", w.WorkspaceID, err)
		}
		if err != nil || environments.WorkspaceID != w.WorkspaceID {
			return checksFailure("check_artifact_invalid", "workspaces.environment_file", w.WorkspaceID, err)
		}
		add(checkRaw)
		add(envRaw)
		args.WorkspacePolicies = append(args.WorkspacePolicies, ledger.WorkspacePolicy{WorkspaceID: w.WorkspaceID, CheckPolicyHash: checkHash, EnvironmentPolicyHash: envHash})
		for _, path := range w.ManifestFiles {
			body, err := read(path, "workspaces.manifest_files", w.WorkspaceID, ledgerstore.MaxBodyBytes)
			if err != nil {
				return err
			}
			digest, err := ledger.LoadFileManifest(bytes.NewReader(body), MaxManifestRows, func(ledger.ValidationFile) error { return nil })
			if err != nil {
				return checksFailure("check_artifact_invalid", "workspaces.manifest_files", w.WorkspaceID, err)
			}
			absolute, err := filepath.Abs(path)
			if err != nil {
				return err
			}
			manifestPaths[digest] = absolute
			add(body)
		}
		for _, check := range checks.Checks {
			for _, file := range check.DefiningFiles {
				body, err := readDefiningFile(w.DefiningRoot, file)
				if err != nil {
					return checksFailure("check_artifact_invalid", "checks.defining_files", w.WorkspaceID, err)
				}
				add(body)
			}
			template, err := validation.CanaryTemplate(check.Adapter, check.AdapterVersion)
			if err != nil || check.Canary.TemplateSHA256 != add(template) {
				return checksFailure("check_artifact_invalid", "checks.canary.template_sha256", w.WorkspaceID, nil)
			}
			if !slices.ContainsFunc(environments.Environments, func(e ledger.EnvironmentSpec) bool {
				return e.EnvironmentID == check.EnvironmentID && e.ExecutableID == check.ExecutableID && (check.Adapter == "python-unittest") == (e.Python != nil)
			}) {
				return checksFailure("check_artifact_invalid", "checks.environment_id", w.WorkspaceID, nil)
			}
		}
		for _, env := range environments.Environments {
			roots := []string{}
			for _, check := range checks.Checks {
				if check.EnvironmentID == env.EnvironmentID {
					roots = append(roots, filepath.Join(w.DefiningRoot, filepath.FromSlash(check.WorkingDirectory)))
				}
			}
			if len(roots) == 0 {
				roots = append(roots, w.DefiningRoot)
			}
			for _, root := range roots {
				for _, file := range env.LockFiles {
					body, err := readDefiningFile(root, file)
					if err != nil {
						return checksFailure("check_artifact_invalid", "environment.lock_files", w.WorkspaceID, err)
					}
					add(body)
				}
			}
			for _, digest := range []ledger.Digest{env.ToolchainManifestSHA256, env.DependencyManifestSHA256} {
				if _, ok := manifestPaths[digest]; !ok {
					return checksFailure("check_artifact_invalid", "environment.manifest_sha256", w.WorkspaceID, nil)
				}
			}
		}
	}
	removed := map[uuid.UUID]bool{}
	for _, id := range input.RemoveWorkspaces {
		if removed[id] || ids[id] || !slices.ContainsFunc(active.Target.WorkspacePolicies, func(p ledger.WorkspacePolicy) bool { return p.WorkspaceID == id }) {
			return checksFailure("check_artifact_invalid", "remove_workspaces", id, nil)
		}
		removed[id] = true
	}
	for _, old := range active.Target.WorkspacePolicies {
		if !ids[old.WorkspaceID] && !removed[old.WorkspaceID] {
			return checksFailure("check_artifact_invalid", "remove_workspaces", old.WorkspaceID, nil)
		}
	}
	slices.SortFunc(args.WorkspacePolicies, func(a, b ledger.WorkspacePolicy) int { return bytes.Compare(a.WorkspaceID[:], b.WorkspaceID[:]) })
	refs := make([]ledger.Digest, 0, len(bodies))
	for digest := range bodies {
		refs = append(refs, digest)
	}
	slices.SortFunc(refs, func(a, b ledger.Digest) int { return bytes.Compare(a[:], b[:]) })
	for _, digest := range refs {
		body := bodies[digest]
		artifact := Artifact{SHA256: digest, Bytes: int64(len(body)), Data: body}
		// Large manifests stay external, approved by digest and size, never path.
		if path, ok := manifestPaths[digest]; ok && len(body) > 64<<10 {
			artifact.Data, artifact.File = nil, path
		}
		doc.Artifacts = append(doc.Artifacts, artifact)
	}
	publishRaw, err := json.Marshal(ledger.SetupChecksArguments{BodySetSHA256: bodySetDigest(refs), BodyCount: int64(len(refs))})
	if err != nil {
		return err
	}
	activationRaw, err := json.Marshal(args)
	if err != nil {
		return err
	}
	target := Target{Kind: "colony", ID: doc.ColonyID}
	doc.Steps = append(doc.Steps, Step{CommandID: uuid.NewV7(), Operation: "checks.publish", Target: target, ExpectedRevision: state.ChecksRevision, Arguments: publishRaw}, Step{CommandID: uuid.NewV7(), Operation: "checks.activate", Target: target, Arguments: activationRaw})
	return validateChecksArtifacts(args, bodies)
}

func validateChecksActivation(requestID, pinID uuid.UUID, args checksActivationArguments) error {
	notBefore := int64(0)
	switch args.Schedule.Mode {
	case ledger.ScheduleImmediate:
		if args.Schedule.NotBefore != "" {
			return ledger.ErrInvalid
		}
	case ledger.ScheduleNotBefore:
		var err error
		notBefore, err = workspace.ParseActivationTimestamp(args.Schedule.NotBefore)
		if err != nil {
			return err
		}
	default:
		return ledger.ErrInvalid
	}
	affected := make([]uuid.UUID, 0, len(args.WorkspacePolicies))
	for _, policy := range args.WorkspacePolicies {
		affected = append(affected, policy.WorkspaceID)
	}
	// Validate the prospective payload with its frozen codec; Core supplies the
	// actual admission instant, affected set and pin when it admits the request.
	request := ledger.PolicyActivationRequested{RequestID: requestID, OwnerApprovalID: args.OwnerApprovalID, PinID: pinID, FieldLawSHA256: args.FieldLawSHA256, ValidationPolicyHash: args.ValidationPolicyHash, WorkspacePolicies: args.WorkspacePolicies, AffectedWorkspaceIDs: affected, ExpectedActiveRecordHash: args.ExpectedActiveHash, Schedule: args.Schedule.Mode, NotBeforeUTCNS: notBefore}
	if args.Replace != nil {
		request.ReplacesRequestID, request.ReplacesRevision = args.Replace.RequestID, int64(args.Replace.Revision)
	}
	_, err := request.Encode()
	return err
}

// Validate transitive bodies before publication as well as after review decode.
// Manifest rows describe external trees: neither doctor nor setup verifies them.
func validateChecksArtifacts(args checksActivationArguments, bodies map[ledger.Digest][]byte) error {
	if _, err := law.Load(bodies[args.FieldLawSHA256], law.StandardV1()); err != nil {
		return checksFailure("check_artifact_invalid", "field_law", uuid.UUID{}, err)
	}
	if _, err := law.LoadValidationPolicy(bodies[args.ValidationPolicyHash], law.StandardV1()); err != nil {
		return checksFailure("check_artifact_invalid", "validation_policy", uuid.UUID{}, err)
	}
	for _, policy := range args.WorkspacePolicies {
		checks, _, err := ledger.LoadWorkspaceChecks(bodies[policy.CheckPolicyHash])
		if errors.Is(err, ledger.ErrUnsupportedValidation) {
			return checksFailure("check_adapter_unsupported", "checks", policy.WorkspaceID, err)
		}
		if err != nil || checks.WorkspaceID != policy.WorkspaceID {
			return checksFailure("check_artifact_invalid", "checks", policy.WorkspaceID, err)
		}
		envs, _, err := ledger.LoadEnvironmentPolicy(bodies[policy.EnvironmentPolicyHash])
		if errors.Is(err, ledger.ErrUnsupportedValidation) {
			return checksFailure("check_adapter_unsupported", "environment", policy.WorkspaceID, err)
		}
		if err != nil || envs.WorkspaceID != policy.WorkspaceID {
			return checksFailure("check_artifact_invalid", "environment", policy.WorkspaceID, err)
		}
		for _, check := range checks.Checks {
			if !slices.ContainsFunc(envs.Environments, func(e ledger.EnvironmentSpec) bool {
				return e.EnvironmentID == check.EnvironmentID && e.ExecutableID == check.ExecutableID && (check.Adapter == "python-unittest") == (e.Python != nil)
			}) {
				return checksFailure("check_artifact_invalid", "checks.environment_id", policy.WorkspaceID, nil)
			}
			template, err := validation.CanaryTemplate(check.Adapter, check.AdapterVersion)
			if err != nil || !bytes.Equal(bodies[check.Canary.TemplateSHA256], template) {
				return checksFailure("check_artifact_invalid", "checks.canary", policy.WorkspaceID, nil)
			}
			for _, env := range envs.Environments {
				if env.EnvironmentID != check.EnvironmentID {
					continue
				}
				for _, lock := range env.LockFiles {
					path := filepath.ToSlash(filepath.Join(check.WorkingDirectory, lock.Path))
					for _, pin := range check.DefiningFiles {
						if strings.EqualFold(path, pin.Path) && (lock.SHA256 != pin.SHA256 || lock.Bytes != pin.Bytes) {
							return checksFailure("check_artifact_invalid", "environment.lock_files", policy.WorkspaceID, nil)
						}
					}
				}
			}
			for _, file := range check.DefiningFiles {
				body, ok := bodies[file.SHA256]
				if !ok || int64(len(body)) != file.Bytes || ledger.Digest(sha256.Sum256(body)) != file.SHA256 {
					return checksFailure("check_artifact_invalid", "checks.defining_files", policy.WorkspaceID, nil)
				}
			}
		}
		for _, env := range envs.Environments {
			for _, file := range env.LockFiles {
				body, ok := bodies[file.SHA256]
				if !ok || int64(len(body)) != file.Bytes || ledger.Digest(sha256.Sum256(body)) != file.SHA256 {
					return checksFailure("check_artifact_invalid", "environment.lock_files", policy.WorkspaceID, nil)
				}
			}
			for _, digest := range []ledger.Digest{env.ToolchainManifestSHA256, env.DependencyManifestSHA256} {
				got, err := ledger.LoadFileManifest(bytes.NewReader(bodies[digest]), MaxManifestRows, func(ledger.ValidationFile) error {
					if env.Python != nil && digest == env.DependencyManifestSHA256 {
						return ledger.ErrInvalid
					}
					return nil
				})
				if err != nil || got != digest {
					return checksFailure("check_artifact_invalid", "environment.manifest_sha256", policy.WorkspaceID, err)
				}
			}
		}
	}
	return nil
}

func applyChecksActivation(ctx context.Context, services Services, step Step, args checksActivationArguments, bodies map[ledger.Digest][]byte) (_ Receipt, err error) {
	artifacts := map[ledger.Digest][]byte{args.FieldLawSHA256: bodies[args.FieldLawSHA256], args.ValidationPolicyHash: bodies[args.ValidationPolicyHash]}
	for _, policy := range args.WorkspacePolicies {
		artifacts[policy.CheckPolicyHash], artifacts[policy.EnvironmentPolicyHash] = bodies[policy.CheckPolicyHash], bodies[policy.EnvironmentPolicyHash]
	}
	request := workspace.ActivationRequest{RequestID: step.CommandID, OwnerApprovalID: args.OwnerApprovalID, Actor: ledger.ActorOwner, Target: args.target(), ExpectedActiveRecordHash: args.ExpectedActiveHash, Schedule: workspace.ActivationSchedule{Mode: args.Schedule.Mode, NotBefore: args.Schedule.NotBefore}, Artifacts: artifacts}
	var state workspace.ActivationState
	if args.Replace == nil {
		state, err = services.Workspace.RequestActivation(ctx, request)
	} else {
		state, err = services.Workspace.ReplaceActivation(ctx, workspace.ActivationReplacement{Request: request, ExpectedPendingID: args.Replace.RequestID, ExpectedPendingRevision: args.Replace.Revision})
	}
	if err != nil {
		return Receipt{}, err
	}
	if state.State == "pending" {
		if err := services.Workspace.AdvanceActivation(ctx); err != nil {
			return Receipt{}, err
		}
	}
	reader, err := ledger.OpenReader(services.Store.LogDir(), ledger.ReadOptions{Colony: services.Store.Colony(), Through: services.Store.Durable(), Consume: ledger.Consumption{ledger.TypePolicyActivationRequested: {1}}})
	if err != nil {
		return Receipt{}, err
	}
	defer func() { err = errors.Join(err, reader.Close()) }()
	for {
		commit, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return Receipt{}, ErrInconsistent
		}
		if err != nil {
			return Receipt{}, err
		}
		for _, record := range commit.Records {
			if record.Hash == state.RequestRecordHash.String() {
				return Receipt{CommandID: step.CommandID, Operation: step.Operation, Target: step.Target, SubmissionSHA256: state.RequestRecordHash, Revision: int64(record.Seq), Sequence: record.Seq}, nil
			}
		}
	}
}

func applyChecks(ctx context.Context, services Services, directory string, doc ReviewDocument) ([]Receipt, error) {
	target := Target{Kind: "colony", ID: doc.ColonyID}
	fail := func(err error) ([]Receipt, error) { return nil, classify(err, doc.Operation, target) }
	state, err := Load(ctx, services.Store)
	if err != nil {
		return fail(err)
	}
	if err := state.requireManaged(); err != nil {
		return fail(err)
	}
	if state.ColonyID != doc.ColonyID || services.Workspace == nil || filepath.Clean(filepath.Dir(services.Store.LogDir())) != directory {
		return fail(ledger.ErrInvalid)
	}
	value, err := stepValue(doc.Steps[0])
	if err != nil {
		return fail(err)
	}
	sub := setupSubmission(doc.Steps[0], *value.(*ledger.SetupChecksArguments))
	published, duplicate, err := existingReceipt(state, doc.Steps[0].CommandID, sub)
	if err != nil {
		return fail(err)
	}
	value, err = stepValue(doc.Steps[1])
	if err != nil {
		return fail(err)
	}
	args := *value.(*checksActivationArguments)
	// A completed explicit retry needs neither original files nor retained
	// bodies. Native request dedup still checks its entire approved meaning.
	if duplicate {
		if _, err := services.Workspace.ActivationStatus(ctx, ledger.ActorOwner, doc.Steps[1].CommandID); err == nil {
			activated, err := applyChecksActivation(ctx, services, doc.Steps[1], args, nil)
			if err != nil {
				return fail(err)
			}
			return []Receipt{published, activated}, nil
		}
	}
	active, err := services.Workspace.ActivePolicy(ctx, ledger.ActorOwner)
	if err != nil && !noActivePolicy(err) {
		return fail(err)
	}
	if active.RecordHash != args.ExpectedActiveHash {
		return fail(checksFailure("stale_revision", "expected_active_hash", uuid.UUID{}, workspace.ErrRevision))
	}
	if args.Schedule.Mode == ledger.ScheduleNotBefore {
		notBefore, err := workspace.ParseActivationTimestamp(args.Schedule.NotBefore)
		if err != nil || notBefore <= time.Now().UnixNano() {
			return fail(checksFailure("review_invalid", "schedule.not_before", uuid.UUID{}, err))
		}
	}
	inspection, err := workspace.InspectState(ctx, services.Store, directory)
	if err != nil {
		return fail(err)
	}
	var pending *workspace.ActivationState
	for _, activation := range inspection.Activations() {
		if activation.State == "pending" {
			pending = &activation
			break
		}
	}
	if args.Replace != nil {
		if pending == nil || pending.RequestID != args.Replace.RequestID || pending.Revision != args.Replace.Revision {
			return fail(checksFailure("stale_revision", "replace", uuid.UUID{}, workspace.ErrRevision))
		}
	} else if pending != nil {
		return nil, &Failure{Code: "activation_pending", Target: Target{Kind: "activation", ID: pending.RequestID}, Path: "replace", FixCommand: "checks set --input --review-out"}
	}
	var bodies map[ledger.Digest][]byte
	if duplicate {
		bodies = make(map[ledger.Digest][]byte, len(doc.Artifacts))
		for _, artifact := range doc.Artifacts {
			body, err := services.Store.ReadBody(ctx, artifact.SHA256)
			if err != nil {
				return fail(checksFailure("check_body_missing", "artifacts", uuid.UUID{}, err))
			}
			bodies[artifact.SHA256] = body
		}
	} else {
		bodies, err = reviewedArtifacts(doc)
		if err != nil {
			return fail(err)
		}
	}
	if err := validateChecksArtifacts(args, bodies); err != nil {
		return fail(err)
	}
	if !duplicate {
		published, err = submitSetup(ctx, services.Store, state, doc.Steps[0].CommandID, sub, bodies)
		if err != nil {
			return fail(err)
		}
	}
	activated, err := applyChecksActivation(ctx, services, doc.Steps[1], args, bodies)
	if err != nil {
		return []Receipt{published}, classify(err, doc.Operation, target)
	}
	return []Receipt{published, activated}, nil
}

func noActivePolicy(err error) bool {
	var unavailable *workspace.UnavailableError
	return errors.As(err, &unavailable) && unavailable.Reason == "no_active_policy"
}
