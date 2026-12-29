package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/agents"
	"github.com/Darius-PJ/dwarf-harness/internal/core/credentials"
	"github.com/Darius-PJ/dwarf-harness/internal/core/durable"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/providers"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/setup"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

var workspaceOpenOverride func(context.Context, *ledgerstore.Store, string, workspace.Config) (*workspace.Service, workspace.Reconciliation, error)
var workspaceCloseOverride func(*agents.Service, func() error) error

var ErrSettingsFile = errors.New("settings file unreadable")

// Failure contains only public classes. The originating error is never sent to
// a view. Conditions preserve Core's existing startup refusal evidence.
type Failure struct {
	Stage      string         `json:"stage"`
	Class      string         `json:"class"`
	Code       string         `json:"code"`
	Conditions []string       `json:"conditions,omitempty"`
	Target     setup.Target   `json:"target"`
	Refusal    *setup.Failure `json:"refusal,omitempty"`
	cause      error
}

func (f *Failure) Error() string { return "startup refused: " + f.Stage + ": " + f.Class }
func (f *Failure) Unwrap() error { return f.cause }

// Configuration supplies the owner's configuration source and managed
// credential selection. Load runs before agents open; Bindings runs afterwards.
type Configuration struct {
	Load     func(context.Context, *ledgerstore.Store) (terminal.Settings, bool, error)
	Bindings func(context.Context, *agents.Service, terminal.Settings) (terminal.Settings, error)
}

// Composition owns the single ordered startup and reverse dependency drain.
// A direct owner command may stop after any stage, before EnableTurnLoop.
// Methods are called serially; only the ready Service is shared with dispatch.
type Composition struct {
	Dir              string
	Settings         terminal.Settings
	Output           io.Writer
	Store            *ledgerstore.Store
	Service          *agents.Service
	Workspace        *workspace.Service
	Report           agents.Reconciliation
	WorkspaceReport  workspace.Reconciliation
	FolderRecovery   []session.FolderRecovery
	CommandRecovery  []session.CommandRecovery
	DisabledServices []launcher.ServiceConnection
	Bound            []terminal.ScopeBinding
	Conditions       []string
	stage            int
	configuration    Configuration
	managed          bool
	validation       *launcher.ValidationStartup
	midTurn          *launcher.MidTurnStartup
	windowAttached   bool
}

func NewComposition(dir string, configuration Configuration, output io.Writer) *Composition {
	if output == nil {
		output = io.Discard
	}
	return &Composition{Dir: dir, configuration: configuration, Output: output}
}
func (c *Composition) failure(stage string, err error) *Failure {
	failure := &Failure{Stage: stage, Class: Describe(err), Code: "startup_failed", Target: setup.Target{Kind: "colony"}, cause: err}
	if c.Store != nil {
		failure.Target.ID = c.Store.Colony()
	}
	for _, condition := range c.Conditions {
		switch condition {
		case "process_unconfirmed", "private_integrity", "service_recovery_pending":
			failure.Conditions = append(failure.Conditions, condition)
		}
	}
	return failure
}
func (c *Composition) Compose(ctx context.Context, claim *ledgerstore.Claim) *Failure {
	if failure := c.OpenStore(claim); failure != nil {
		return failure
	}
	for _, stage := range []func(context.Context) *Failure{c.OpenAgents, c.OpenWorkspace, c.RecoverMidTurnChecks, c.RecoverLoops, c.RecoverValidations, c.BindCredentials, c.EnableTurnLoop} {
		if failure := stage(ctx); failure != nil {
			return failure
		}
	}
	return nil
}
func (c *Composition) OpenStore(claim *ledgerstore.Claim) *Failure {
	if c.stage != 0 {
		return c.failure("colony", agents.ErrInvalid)
	}
	var err error
	if claim == nil {
		c.Store, _, err = ledgerstore.Open(c.Dir, ledger.Defined())
	} else {
		c.Store, _, err = claim.Open(ledger.Defined())
	}
	if err != nil {
		return c.failure("colony", err)
	}
	c.stage = 1
	return nil
}
func (c *Composition) OpenAgents(ctx context.Context) *Failure {
	if c.stage != 1 {
		return c.failure("core", agents.ErrInvalid)
	}
	var err error
	if c.configuration.Load == nil {
		return c.failure("settings", agents.ErrInvalid)
	}
	c.Settings, c.managed, err = c.configuration.Load(ctx, c.Store)
	if err != nil {
		return c.failure("settings", err)
	}
	c.Service, c.Report, err = agents.OpenPaid(ctx, c.Store, c.Dir, agents.DefaultLimits(), agents.PaidOptions{Limits: agents.DefaultPaidLimits()})
	if err != nil {
		return c.failure("core", err)
	}
	c.stage = 2
	return nil
}
func (c *Composition) OpenWorkspace(ctx context.Context) *Failure {
	if c.stage != 2 {
		return c.failure("workspace", agents.ErrInvalid)
	}
	profile := workspace.ProvisionalCapacityProfile()
	profile.Validation = c.Settings.ValidationCapacity
	cfg := workspace.Config{Capacity: &profile}
	var err error
	if workspaceOpenOverride != nil {
		c.Workspace, c.WorkspaceReport, err = workspaceOpenOverride(ctx, c.Store, c.Dir, cfg)
	} else {
		c.Workspace, c.WorkspaceReport, err = workspace.Open(ctx, c.Store, c.Dir, cfg)
	}
	if err != nil {
		if blocked, _ := workspace.ClassifyExecutionFailure(err); blocked {
			c.Conditions = append(c.Conditions, "process_unconfirmed")
			_, recoveryErr := c.Service.ReconcileServiceEvidence(ctx, nil)
			_ = c.printService(ctx, recoveryErr)
		}
		return c.failure("workspace", err)
	}
	// Missing protection disables only folder access, never host startup.
	var program string
	if exe, err := os.Executable(); err == nil && filepath.IsAbs(exe) {
		program = filepath.Dir(exe)
	}
	appData, err := durable.FolderAppData()
	if err != nil {
		appData = nil
	}
	c.Service.AttachFolders(c.Workspace, program, appData)
	c.FolderRecovery, err = c.Service.RecoverFolderChanges(ctx)
	if c.Output != io.Discard {
		for _, report := range c.FolderRecovery {
			if writeErr := terminal.WriteFolderRecovery(c.Output, report); writeErr != nil {
				return c.failure("folder recovery", writeErr)
			}
		}
		c.FolderRecovery = nil
	}
	if err != nil {
		return c.failure("folder recovery", err)
	}
	c.CommandRecovery, err = c.Service.RecoverCommands(ctx)
	if c.Output != io.Discard {
		for _, report := range c.CommandRecovery {
			if writeErr := terminal.WriteCommandRecovery(c.Output, report); writeErr != nil {
				return c.failure("command recovery", writeErr)
			}
		}
		c.CommandRecovery = nil
	}
	if err != nil {
		return c.failure("command recovery", err)
	}
	c.stage = 3
	return nil
}

// RecoverMidTurnChecks attaches the one runner before any parent tool recovery.
// It reconciles ledger-derived children even when the optional tool is disabled.
func (c *Composition) RecoverMidTurnChecks(ctx context.Context) *Failure {
	if c.stage != 3 {
		return c.failure("mid-turn recovery", agents.ErrInvalid)
	}
	profile := workspace.ProvisionalCapacityProfile()
	profile.Validation = c.Settings.ValidationCapacity
	if err := c.Service.AttachValidations(ctx, agents.ValidationOptions{Workspace: c.Workspace, Capacity: &profile}); err != nil {
		return c.failure("validation recovery", err)
	}
	if c.Service.ValidationStartupReason() == "" && c.Service.MidTurnStartupReason() == "checks_disabled" {
		c.midTurn = &launcher.MidTurnStartup{Disabled: "checks_disabled", Runs: []launcher.MidTurnRecovery{}}
		if err := terminal.WriteHostCause(c.Output, "checks_disabled"); err != nil {
			return c.failure("mid-turn recovery", err)
		}
	}
	reports, err := c.Service.ReconcileMidTurnChecks(ctx)
	for _, report := range reports {
		if c.midTurn == nil {
			c.midTurn = &launcher.MidTurnStartup{Runs: []launcher.MidTurnRecovery{}}
		}
		if len(c.midTurn.Runs) < 32 {
			c.midTurn.Runs = append(c.midTurn.Runs, launcher.MidTurnRecovery{RunID: report.RunID, State: report.State, Reason: report.Reason, Directory: report.Directory})
		} else {
			c.midTurn.More++
		}
		if writeErr := terminal.WriteMidTurnRecovery(c.Output, report.RunID.String(), report.State, report.Reason, report.Directory); writeErr != nil {
			return c.failure("mid-turn recovery", writeErr)
		}
	}
	if err != nil {
		_ = terminal.WriteHostCause(c.Output, "checks_recording_failed")
		return c.failure("mid-turn recovery", err)
	}
	c.stage = 4
	return nil
}

func (c *Composition) RecoverLoops(ctx context.Context) *Failure {
	if c.stage != 4 {
		return c.failure("turn recovery", agents.ErrInvalid)
	}
	if err := c.Service.RecoverOnlineActions(ctx); err != nil {
		return c.failure("online action recovery", err)
	}
	fmt.Fprintf(c.Output, "[terminal] colony opened: %d integrity issues, %d pending paid attempts, %d unresumable turns\n", len(c.Report.Issues), len(c.Report.PendingPaid), len(c.Report.PendingLoops))
	for _, pending := range c.Report.PendingLoops {
		if pending.ToolID != (uuid.UUID{}) {
			continue
		}
		_, err := c.Service.ReconcileLoop(ctx, agents.LoopReconciliation{CommandID: uuid.NewV7(), TurnID: pending.TurnID, ExpectedOwnerVersion: pending.OwnerVersion})
		if errors.Is(err, agents.ErrRecoveryPending) {
			fmt.Fprintf(c.Output, "[terminal] turn %s recovery pending: %s\n", pending.TurnID, Describe(err))
			continue
		}
		if err != nil {
			return c.failure("turn recovery", err)
		}
	}
	c.stage = 5
	return nil
}
func (c *Composition) RecoverValidations(ctx context.Context) *Failure {
	if c.stage != 5 {
		return c.failure("validation recovery", agents.ErrInvalid)
	}
	disabled := c.Service.ValidationStartupReason()
	if disabled != "" {
		c.validation = &launcher.ValidationStartup{Disabled: disabled, Requests: []launcher.ValidationRecovery{}}
		if err := terminal.WriteHostCause(c.Output, disabled); err != nil {
			return c.failure("validation recovery", err)
		}
	}
	views, err := c.Service.ReconcileValidations(ctx)
	for _, view := range views {
		if c.validation == nil {
			c.validation = &launcher.ValidationStartup{Requests: []launcher.ValidationRecovery{}}
		}
		if len(c.validation.Requests) < 32 {
			c.validation.Requests = append(c.validation.Requests, launcher.ValidationRecovery{ValidationID: view.ValidationID, State: view.State, Reason: view.Reason})
			if writeErr := terminal.WriteValidationRecovery(c.Output, view.ValidationID.String(), view.State, view.Reason); writeErr != nil {
				return c.failure("validation recovery", writeErr)
			}
		} else {
			c.validation.More++
		}
	}
	if err != nil {
		return c.failure("validation recovery", err)
	}
	workspaces, err := c.Workspace.ListWorkspaces()
	if err != nil {
		return c.failure("promotion recovery", err)
	}
	pending := map[uuid.UUID]string{}
	for _, ws := range workspaces {
		recovery, err := c.Workspace.ReconcilePromotions(ctx, ws.ID)
		var unavailable *workspace.UnavailableError
		if err != nil && (ctx.Err() != nil || recovery.Pending == "" || !errors.As(err, &unavailable) || unavailable.Reason != recovery.Pending) {
			return c.failure("promotion recovery", err)
		}
		for _, ended := range recovery.Ended {
			if err := terminal.WritePromotionRecovery(c.Output, ended.RequestID.String(), ended.State, ended.Reason); err != nil {
				return c.failure("promotion recovery", err)
			}
		}
		if recovery.Pending != "" {
			pending[ws.ID] = recovery.Pending
			if err := terminal.WritePromotionRecovery(c.Output, recovery.PendingRequestID.String(), "recovery_pending", recovery.Pending); err != nil {
				return c.failure("promotion recovery", err)
			}
		}
	}
	if err := c.Service.StartPromotions(ctx, pending); err != nil {
		return c.failure("promotion recovery", err)
	}
	c.stage = 6
	return nil
}
func (c *Composition) BindCredentials(ctx context.Context) *Failure {
	if c.stage != 6 {
		return c.failure("credential binding", agents.ErrInvalid)
	}
	if c.managed {
		if c.configuration.Bindings == nil {
			return c.failure("credential binding", agents.ErrInvalid)
		}
		var err error
		c.Settings, err = c.configuration.Bindings(ctx, c.Service, c.Settings)
		if err != nil {
			return c.failure("credential binding", err)
		}
	}
	for _, b := range c.Settings.CredentialBindings {
		var origin agents.Binding
		// A managed search-only account may have no model context. Use the
		// lowest context ID (LoadConfiguration order) as the owner command's
		// origin in that case, not as a source of credential authority.
		if c.managed && len(c.Settings.Contexts) > 0 {
			first := c.Settings.Contexts[0]
			origin = agents.Binding{AgentID: first.AgentID, ContextID: first.ContextID}
		}
		for _, setting := range c.Settings.Contexts {
			if setting.CredentialScopeID == b.ScopeID {
				origin = agents.Binding{AgentID: setting.AgentID, ContextID: setting.ContextID}
				break
			}
		}
		scope, err := c.Service.CredentialScopeStatus(ctx, agents.CredentialScopeLookup{ScopeID: b.ScopeID})
		if err != nil {
			return c.failure("credential binding", err)
		}
		version := uuid.NewV7()
		_, err = c.Service.BindCredential(ctx, origin, agents.CredentialBinding{CommandID: uuid.NewV7(), ScopeID: b.ScopeID, ExpectedVersion: scope.Version, Provider: b.Provider, CredentialVersion: version, SourceKind: b.SourceKind, SourceLocator: b.SourceLocator, RevokePreviousVersion: b.RevokePreviousVersion})
		if err != nil {
			failure := c.failure("credential binding", err)
			failure.Target = setup.Target{Kind: "credential", ID: b.ScopeID}
			return failure
		}
		after, err := c.Service.CredentialScopeStatus(ctx, agents.CredentialScopeLookup{ScopeID: b.ScopeID})
		if err != nil {
			return c.failure("credential binding", err)
		}
		binding := terminal.ScopeBinding{ScopeID: b.ScopeID, Provider: b.Provider, Version: version}
		for _, id := range after.ActiveVersions {
			if id != version {
				binding.Others = append(binding.Others, id)
			}
		}
		c.Bound = append(c.Bound, binding)
	}
	if err := c.Service.BindOnlineServices(ctx); err != nil {
		return c.failure("online credential binding", err)
	}
	connections, err := connectedServices(ctx, c.Service)
	if err != nil {
		return c.failure("online credential binding", err)
	}
	for _, row := range connections {
		if row.Disabled == "" {
			continue
		}
		if c.Output == nil || c.Output == io.Discard {
			c.DisabledServices = append(c.DisabledServices, row)
		} else if err := terminal.WriteDisabledService(c.Output, row); err != nil {
			return c.failure("online credential binding", err)
		}
	}
	c.stage = 7
	return nil
}
func (c *Composition) EnableTurnLoop(ctx context.Context) *Failure {
	if c.stage != 7 {
		return c.failure("turn loop", agents.ErrInvalid)
	}
	options := agents.LoopOptions{}
	for _, setting := range c.Settings.Contexts {
		loop := setup.LoopSetting(agents.Binding{AgentID: setting.AgentID, ContextID: setting.ContextID}, setting.Configuration())
		if err := agents.ValidateSetupTemplate(loop); err != nil {
			return c.failure("turn loop", &setup.Failure{Code: "review_invalid", Path: "turn_policy", FixCommand: "context configure --input --review-out", Target: setup.Target{Kind: "context", ID: setting.ContextID, AgentID: setting.AgentID}})
		}
		options.Contexts = append(options.Contexts, loop)
	}
	if err := c.Service.EnableTurnLoop(ctx, c.Workspace, options); err != nil {
		if errors.Is(err, agents.ErrIntegrity) {
			c.Conditions = append(c.Conditions, "private_integrity")
			_, recoveryErr := c.Service.ReconcileServiceEvidence(ctx, nil)
			_ = c.printService(ctx, recoveryErr)
		}
		return c.failure("turn loop", err)
	}
	_, recoveryErr := c.Service.ReconcileServiceEvidence(ctx, &agents.ServiceHostReports{ProcessClosures: c.WorkspaceReport.ProcessClosures})
	if err := terminal.WriteStartup(c.Output, c.Settings, c.Bound); err != nil {
		return c.failure("turn loop", err)
	}
	if err := c.printService(ctx, recoveryErr); err != nil {
		return c.failure("turn loop", err)
	}
	c.stage = 8
	return nil
}
func (c *Composition) printService(ctx context.Context, recoveryErr error) error {
	if recoveryErr != nil {
		c.Conditions = append(c.Conditions, "service_recovery_pending")
	}
	condition := ""
	for _, v := range c.Conditions {
		if condition != "" {
			condition += "; "
		}
		condition += v
	}
	snapshot, err := c.Service.ServiceStatusSnapshot(ctx)
	if err != nil {
		return terminal.WriteServiceStatus(c.Output, nil, condition)
	}
	return terminal.WriteServiceStatus(c.Output, &snapshot, condition)
}
func (c *Composition) Summary() launcher.StartupSummary {
	summary := launcher.StartupSummary{IntegrityIssues: int64(len(c.Report.Issues)), PendingPaid: int64(len(c.Report.PendingPaid)), UnresumableTurns: int64(len(c.Report.PendingLoops)), Conditions: append([]string{}, c.Conditions...), Credentials: []launcher.CredentialVersion{}}
	for _, b := range c.Bound {
		summary.Credentials = append(summary.Credentials, launcher.CredentialVersion{ScopeID: b.ScopeID, Provider: b.Provider, Version: b.Version, OtherVersions: int64(len(b.Others))})
	}
	if c.validation != nil {
		value := *c.validation
		value.Requests = append([]launcher.ValidationRecovery{}, value.Requests...)
		summary.Validation = &value
	}
	if c.midTurn != nil {
		value := *c.midTurn
		value.Runs = append([]launcher.MidTurnRecovery{}, value.Runs...)
		summary.MidTurn = &value
	}
	return summary
}
func (c *Composition) Close() error {
	var err error
	if c.Service != nil {
		err = errors.Join(err, c.Service.StopValidations(context.Background()))
		err = errors.Join(err, c.Service.Close())
	}
	if c.Workspace != nil {
		if workspaceCloseOverride != nil {
			err = errors.Join(err, workspaceCloseOverride(c.Service, c.Workspace.Close))
		} else {
			err = errors.Join(err, c.Workspace.Close())
		}
	}
	if c.Store != nil {
		err = errors.Join(err, c.Store.Close())
	}
	return err
}
func ReadSettings(path string) (terminal.Settings, error) {
	f, err := os.Open(path)
	if err != nil {
		return terminal.Settings{}, ErrSettingsFile
	}
	raw, readErr := io.ReadAll(io.LimitReader(f, terminal.MaxSettingsBytes+1))
	if errors.Join(readErr, f.Close()) != nil {
		return terminal.Settings{}, ErrSettingsFile
	}
	return terminal.DecodeSettings(raw)
}

// Describe never formats an originating error or a settings member path.
func Describe(err error) string {
	if blocked, _ := workspace.ClassifyExecutionFailure(err); blocked {
		return "process_unconfirmed"
	}
	var refusal *terminal.RefusalError
	if errors.As(err, &refusal) {
		if errors.Is(err, terminal.ErrSettings) {
			return "invalid settings"
		}
		return "invalid command"
	}
	var busy *agents.BusyError
	if errors.As(err, &busy) {
		return "busy"
	}
	for _, known := range publicErrors {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	return "operation failed"
}

// KnownClass validates the fixed class crossing the private startup channel.
func KnownClass(class string) bool {
	for _, known := range publicErrors {
		if class == known.Error() {
			return true
		}
	}
	switch class {
	case "process_unconfirmed", "invalid settings", "invalid command", "busy", "operation failed":
		return true
	}
	return false
}

var publicErrors = []error{
	ErrSettingsFile, terminal.ErrSettings, terminal.ErrCommand, terminal.ErrConfig,
	session.ErrReattachRequired, session.ErrFinished, session.ErrClosed,
	ledgerstore.ErrNotColony, ledgerstore.ErrLocked, ledgerstore.ErrInconsistent,
	agents.ErrDenied, agents.ErrUnavailable, agents.ErrNotBound, agents.ErrClosed, agents.ErrRevision, agents.ErrCommandMismatch,
	agents.ErrInvalid, agents.ErrTooLarge, agents.ErrIntegrity, agents.ErrPoisoned, agents.ErrInconsistent, agents.ErrMaterialization,
	agents.ErrRecoveryPending,
	agents.ErrAssignment, agents.ErrNoEffect, agents.ErrPaidClock, agents.ErrPaidSent, agents.ErrPaidPeriod,
	credentials.ErrUnavailable, credentials.ErrMissing, credentials.ErrInvalid, credentials.ErrReleased, credentials.ErrNative,
	providers.ErrInvalid, providers.ErrUnsupported, providers.ErrExpired, providers.ErrProtocol, providers.ErrLimit, providers.ErrUsage,
	workspace.ErrInvalid, workspace.ErrUnavailable, workspace.ErrBusy, workspace.ErrGitUnavailable, workspace.ErrNotGitRepository, workspace.ErrUnknownWorkspace, workspace.ErrNoScratch,
	context.Canceled, context.DeadlineExceeded,
}
