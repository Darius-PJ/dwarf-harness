package main

import (
	"context"
	"errors"
	"fmt"
	"uuid"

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
		if used[c.CredentialScopeID] {
			continue
		}
		used[c.CredentialScopeID] = true
		latest := -1
		for i, credential := range snapshot.Credentials {
			if credential.ScopeID == c.CredentialScopeID && (latest < 0 || credential.Version > snapshot.Credentials[latest].Version) {
				latest = i
			}
		}
		// An unconfigured scope is a turn refusal, not a reason to fabricate a
		// binding or prevent the owner from opening the terminal.
		if latest < 0 {
			continue
		}
		credential := snapshot.Credentials[latest]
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

func describeSetupFailure(f *setup.Failure) string {
	line := fmt.Sprintf("code=%s target=%s/%s member=%s fix=%q", f.Code, f.Target.Kind, f.Target.ID, f.Path, f.FixCommand)
	if f.Code == "check_adapter_unsupported" {
		line += fmt.Sprintf(" cause=%q", "this build runs go-test-json and python-unittest checks only")
	}
	switch f.Code {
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
		if remote.Reason != "" {
			code = remote.Reason
		}
		cause := terminal.HostCauseFor(code)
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
