package main

import (
	"context"
	"errors"
	"fmt"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/agents"
	"github.com/Darius-PJ/dwarf-harness/internal/core/credentials"
	"github.com/Darius-PJ/dwarf-harness/internal/core/host"
	"github.com/Darius-PJ/dwarf-harness/internal/core/launcherclient"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/providers"
	"github.com/Darius-PJ/dwarf-harness/internal/core/setup"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

// startupConfiguration injects the same configuration selection and credential
// rebinding into the combined program and detached host composition.
func startupConfiguration(inv invocation) host.Configuration {
	return host.Configuration{
		Load: func(ctx context.Context, store *ledgerstore.Store) (terminal.Settings, bool, error) {
			return loadStartupConfiguration(ctx, store, inv.settings, inv.settingsSupplied)
		},
		Bindings: managedCredentialBindings,
	}
}

// loadStartupConfiguration selects the source while the store is held, before
// agents open and before any credential binding.
func loadStartupConfiguration(ctx context.Context, store *ledgerstore.Store, path string, supplied bool) (terminal.Settings, bool, error) {
	var external []byte
	if supplied {
		external = []byte{}
	}
	configuration, err := setup.LoadConfiguration(ctx, store, external)
	if err != nil {
		return terminal.Settings{}, false, err
	}
	if !configuration.Managed {
		s, err := host.ReadSettings(path)
		return s, false, err
	}
	s := terminal.Settings{}
	if configuration.HostSettings != nil {
		s, err = setup.DecodeHostSettings(configuration.HostSettings)
		if err != nil {
			return terminal.Settings{}, true, err
		}
	}
	for _, c := range configuration.Contexts {
		s.Contexts = append(s.Contexts, terminal.ConfiguredContext(c.AgentID, c.ContextID, c.Settings))
	}
	return s, true, nil
}

func managedCredentialBindings(ctx context.Context, service *agents.Service, settings terminal.Settings) (terminal.Settings, error) {
	snapshot, err := service.OwnerSetupSnapshot(ctx)
	if err != nil {
		return settings, err
	}
	used := map[uuid.UUID]bool{}
	for _, c := range settings.Contexts {
		used[c.CredentialScopeID] = true
	}
	for _, route := range snapshot.Routes {
		if route.Enabled && route.Profile.UsageSchema == providers.OpenAISearchSchema {
			used[route.CredentialScopeID] = true
		}
	}
	// The snapshot orders active credentials by scope, then version. Bind
	// only the latest per used scope; a missing one is a turn refusal.
	for i, credential := range snapshot.Credentials {
		if !used[credential.ScopeID] || i+1 < len(snapshot.Credentials) && snapshot.Credentials[i+1].ScopeID == credential.ScopeID {
			continue
		}
		settings.CredentialBindings = append(settings.CredentialBindings, terminal.CredentialBinding{ScopeID: credential.ScopeID, Provider: credential.Provider, SourceKind: credential.SourceKind, SourceLocator: credential.SourceLocator, RevokePreviousVersion: credential.CredentialVersion})
	}
	return settings, nil
}

// startupFailure never formats the wrapped error: native errors may contain
// paths or source locators. Only fixed codes and typed identities cross here.
func startupFailure(err error, target setup.Target, path string) *setup.Failure {
	var failure *setup.Failure
	if errors.As(err, &failure) {
		copy := *failure
		if copy.Path == "" {
			copy.Path = path
		}
		if copy.Target.Kind == "" {
			copy.Target = target
		}
		return &copy
	}
	code, fix := "storage_unavailable", "--colony-dir"
	var cause *agents.RefusalCause
	var refusal *terminal.RefusalError
	switch {
	case errors.As(err, &cause):
		code = cause.Code
		if cause.Scope.Kind != "" {
			target = setup.Target{Kind: cause.Scope.Kind, ID: cause.Scope.ID}
		}
		if cause.RouteID != (uuid.UUID{}) {
			target = setup.Target{Kind: "route", ID: cause.RouteID}
		}
		if cause.CredentialScopeID != (uuid.UUID{}) {
			target = setup.Target{Kind: "credential", ID: cause.CredentialScopeID}
		}
		switch code {
		case "route_missing", "route_revision":
			fix = "route set --input --review-out"
		case "credential_missing":
			fix = "credential bind --input --review-out"
		case "spend_ceiling_missing", "spend_disabled":
			fix = "spend set --input --review-out"
		}
	case errors.As(err, &refusal):
		code, path, fix = "review_invalid", refusal.Path, "--settings"
	case errors.Is(err, ledger.ErrUnsupportedVersion), errors.Is(err, ledger.ErrUnsupportedToolRights), errors.Is(err, ledger.ErrUnsupportedCommand):
		code, fix = "newer_colony", "use the version that changed this colony or a newer one"
	case errors.Is(err, ledgerstore.ErrLocked):
		code, fix = "colony_in_use", "close the direct colony owner (setup, doctor or another Core owner)"
	case errors.Is(err, credentials.ErrMissing):
		code, fix = "credential_missing", "credential bind --input --review-out"
	case errors.Is(err, credentials.ErrUnavailable):
		code, fix = "credential_unsupported", "credential bind --input --review-out"
	case errors.Is(err, credentials.ErrInvalid), errors.Is(err, credentials.ErrNative):
		code, fix = "credential_invalid", "credential bind --input --review-out"
	case errors.Is(err, agents.ErrIntegrity), errors.Is(err, agents.ErrMaterialization):
		code = "private_integrity"
	case errors.Is(err, agents.ErrRevision), errors.Is(err, workspace.ErrRevision):
		code, fix = "stale_revision", "context configure --input --review-out"
	case errors.Is(err, providers.ErrExpired):
		code, fix = "profile_expired", "route set --input --review-out"
	case errors.Is(err, providers.ErrInvalid), errors.Is(err, providers.ErrUnsupported):
		code, fix = "profile_invalid", "route set --input --review-out"
	case errors.Is(err, host.ErrSettingsFile), errors.Is(err, terminal.ErrSettings):
		code, path, fix = "review_invalid", "settings", "--settings"
	case errors.Is(err, agents.ErrInvalid), errors.Is(err, agents.ErrNotBound):
		code, fix = "review_invalid", "context configure --input --review-out"
	}
	if blocked, _ := workspace.ClassifyExecutionFailure(err); blocked {
		code = "process_recovery_required"
	}
	return commandFailure(code, path, fix, target)
}

// startupStage also bounds the set of stages accepted from the child.
func startupStage(stage string) string {
	switch stage {
	case "settings":
		return "reading settings"
	case "colony":
		return "opening the colony"
	case "core", "host spawn":
		return "starting the host"
	case "workspace":
		return "opening the workspace"
	case "turn recovery":
		return "recovering turns"
	case "mid-turn recovery", "validation recovery":
		return "recovering checks"
	case "promotion recovery":
		return "recovering landings"
	case "credential binding":
		return "binding credentials"
	case "turn loop":
		return "starting work"
	case "session":
		return "opening a session"
	case "host endpoint":
		return "securing the host's connection"
	case "host discovery":
		return "publishing the host's connection"
	default:
		return ""
	}
}

const newerColony = "This colony was changed by a newer version of dwarf-harness, so this version can't open it. Use that version or a newer one. Don't delete records."

// A refused start leaves no prompt. Give a repair without copying paths,
// credential sources or free text from the setup report.
func startupAction(failure *host.Failure) string {
	if failure.Code != "startup_failed" {
		return terminal.HostProblem(failure.Code)
	}
	if failure.Class == "process_unconfirmed" {
		return terminal.HostProblem("process_unconfirmed")
	}
	if f := failure.Refusal; f != nil {
		switch f.Code {
		case "newer_colony":
			return newerColony
		case "settings_required":
			return "This colony needs a settings file. Start it with --settings and the file's path."
		case "mixed_configuration":
			return "This colony stores its own settings. Start it without --settings."
		case "creation_incomplete":
			return "Colony creation didn't finish. Apply the original colony create review again."
		case "setup_required":
			return "This colony has no context yet. Use the agent create setup command before starting it."
		case "review_invalid":
			switch f.FixCommand {
			case "--settings":
				return "Check that --settings names a readable, valid settings file."
			case "context configure --input --review-out":
				return "Review the context with the context configure setup command."
			}
			return "Review the host settings with the startup set setup command."
		case "credential_invalid", "credential_missing", "credential_revoked", "credential_unsupported":
			return "The credential isn't usable. Run the doctor command with the host stopped to see which credential to check, then use credential bind."
		case "route_missing", "route_revision", "profile_invalid", "profile_expired":
			return "The model route or its pricing isn't usable. Run the doctor command with the host stopped to find the affected route or context, then review its settings."
		case "spend_ceiling_missing", "spend_period_mismatch", "spend_disabled":
			return "Check your money limits with the spend set setup command."
		case "stale_revision":
			return "The context changed. Review it again with the context configure setup command."
		case "colony_in_use":
			return terminal.HostProblem("non_host_holder")
		case "process_recovery_required":
			return terminal.HostProblem("process_unconfirmed")
		case "private_integrity", "service_recovery_pending":
			return terminal.HostProblem(f.Code)
		}
	}
	if failure.Stage == "colony" {
		return "Check that --colony-dir names an existing colony you can open."
	}
	return "Check the colony's files and run the doctor command with the host stopped before trying again."
}

func describeSetupFailure(f *setup.Failure) string {
	line := fmt.Sprintf("code=%s target=%s/%s member=%s fix=%q", f.Code, f.Target.Kind, f.Target.ID, f.Path, f.FixCommand)
	if f.Code == "check_adapter_unsupported" {
		line += fmt.Sprintf(" cause=%q", "this build runs go-test-json and python-unittest checks only")
	}
	switch f.Code {
	case "newer_colony":
		line += fmt.Sprintf(" cause=%q", newerColony)
	case "workspace_main_checked_out":
		line += ` cause="main is checked out in the repository or one of its worktrees"`
	case "workspace_not_git_repository":
		line += ` cause="the selected workspace is not an existing Git repository"`
	case "workspace_main_missing":
		line += ` cause="the selected repository has no main branch"`
	}
	return line
}

func describe(err error) string {
	var remote *launcherclient.Refusal
	if errors.As(err, &remote) {
		code := string(remote.Code)
		if code == "unauthorized" {
			code = "request_unauthorized"
		}
		cause := terminal.RefusalCauseFor(code, remote.Reason)
		detail := string(remote.Code)
		if remote.Class != "" {
			detail += " " + remote.Class
		}
		if remote.Reason != "" {
			detail += ":" + remote.Reason
		}
		if remote.Name != "" {
			detail += " name=" + remote.Name
		}
		if remote.State != "" {
			detail += " state=" + remote.State
		}
		if remote.ScopeKind != "" {
			detail += " scope_kind=" + remote.ScopeKind
		}
		for _, item := range []struct {
			key string
			id  uuid.UUID
		}{{"scope_id", remote.ScopeID}, {"route", remote.RouteID}, {"credential_scope", remote.CredentialScopeID}} {
			if item.id != (uuid.UUID{}) {
				detail += " " + item.key + "=" + item.id.String()
			}
		}
		if remote.Operation != "" {
			detail += " operation=" + remote.Operation
		}
		if promotion, ok := terminal.PromotionCauseFor(remote.Reason); ok {
			cause = promotion
		} else if next, ok := terminal.ValidationNext(remote.Reason); ok {
			cause.Next = next
		}
		return detail + ": " + cause.Cause + "; next: " + cause.Next
	}
	var validation *agents.ValidationRefusal
	if errors.As(err, &validation) {
		if next, ok := terminal.ValidationNext(validation.Reason); ok {
			return validation.Error() + "; next: " + next
		}
		return validation.Error()
	}
	var busy *agents.BusyError
	if errors.As(err, &busy) {
		return "busy: " + busy.Reason
	}
	var refusal *terminal.RefusalError
	if errors.As(err, &refusal) {
		return refusal.Error()
	}
	var failure *setup.Failure
	if errors.As(err, &failure) {
		return describeSetupFailure(failure)
	}
	var cause *agents.RefusalCause
	if errors.As(err, &cause) {
		return describeSetupFailure(startupFailure(err, setup.Target{}, "dispatch"))
	}
	return host.Describe(err)
}
