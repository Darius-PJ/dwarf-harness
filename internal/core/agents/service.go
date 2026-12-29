package agents

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
)

type privateStore interface {
	Submit(context.Context, ledger.Draft, []ledger.Draft) (ledgerstore.Receipt, error)
	SubmitAt(context.Context, uint64, ledger.Draft, []ledger.Draft) (ledgerstore.Receipt, error)
	PublishBody(context.Context, io.Reader) (ledger.Digest, int64, error)
	ReadBody(context.Context, ledger.Digest) ([]byte, error)
	LogDir() string
	Colony() uuid.UUID
	Durable() uint64
}
type serviceDeps struct {
	beforePublish           func(Binding, string) error
	afterPublish            func(Binding, string)
	beforeRead              func(Binding, string) error
	afterRead               func(Binding, string)
	beforeSubmit            func([]ledger.Draft) []ledger.Draft
	afterCommit             func(Receipt)
	afterScopedSubmit       func()
	afterScopedCommit       func(ScopedReceipt) error
	afterScopedClaim        func(ledger.ScopedSubmission)
	afterLoopCommit         func(ledger.RuntimeLoopReceipt)
	afterFolderIntent       func()
	afterFolderApply        func()
	runCommand              commandRunner
	onlineList              onlineListFunc
	onlineBind              onlineBindFunc
	afterLoopPrepare        func(uuid.UUID)
	afterStopSnapshot       func(ledger.RuntimeContinuationChanged)
	afterReviewCommit       func(ReviewReceipt) error
	afterRegistrationCommit func(RegistrationReceipt) error
	reviewClock             func() (int64, error)
	paidTestAuthority       string
	paidTestRoots           *x509.CertPool
	paidWrapConn            func(net.Conn) net.Conn
	beforeMaterialize       func(Binding, string, string) error
	beforeProjection        func(Binding, string)
	beforeLookup            func()
	beforeHistoryFill       func(historyKey)
	beforeRangeRead         func(after, through uint64)
	historyResolveError     func(historyNeedKind) error
	beforeRefreshWait       func()
	beforeRefreshInstall    func(ledger.Commit)
	beforeReplayWait        func()
	afterCloseFence         func()
	beforeFinishCommit      func(turn uuid.UUID) error // Test seam: its error stands in for CommitObserved's.
	beforeScratchPreflight  func()                     // Test seam: after candidate materialization, before its authority recheck.
	afterServiceCommit      func(*serviceGroup)
	beforeServiceSubmit     func() error // Test seam: its error stands in for SubmitAt's.
	afterServiceTimerArm    func()
	validationStarted       func(pid int, cancel context.CancelFunc)    // Test notice at suspended creation, before I/O starts.
	midTurnStarted          func(run uuid.UUID, ordinal int64, pid int) // Test notice; prompt and lock-free while the child is suspended.
}
type scopeKey struct{ agent, context uuid.UUID }
type scopeGate struct {
	turn  chan struct{}
	users int
}
type agentState struct {
	session, general uuid.UUID
	directory        string
	eligibility      eligibilityState
}
type scopeState struct {
	ids          submissionIDs
	revision     uint64
	heads        map[string]Head
	materials    map[string]string
	materialized map[string]materializationHint
	issues       []IntegrityIssue
	association  contextAssociation
}
type scratchState struct {
	ledger.ScratchCreated
	closed   bool
	sequence uint64
}
type projection struct {
	agents               map[uuid.UUID]agentState
	contexts             map[uuid.UUID]uuid.UUID
	sessions             map[uuid.UUID]uuid.UUID
	scopes               map[scopeKey]*scopeState
	scratches            map[uuid.UUID]scratchState
	authority            int64
	firstColonyUpgrade   uint64
	firstFolderUpgrade   uint64
	firstWebUpgrade      uint64
	firstSearchUpgrade   uint64
	firstCommandUpgrade  uint64
	online               onlineProjection
	folders              map[uuid.UUID]ledger.ToolRightsFolder // Lifetime identities, independent of live grants.
	grants               map[uuid.UUID]grantState
	tasks                map[uuid.UUID]scopedTaskState
	work                 map[uuid.UUID]scopedWorkState
	reviews              map[uuid.UUID]reviewSlot
	resources            map[uuid.UUID]ResourceRegistrationView
	domains              map[uuid.UUID]WorkDomainRegistrationView
	declarations         map[uuid.UUID]DeclarationView
	maxRequest           uuid.UUID
	reviewFloor          int64
	paidRoutes           map[uuid.UUID]ledger.RuntimePaidRouteConfigured
	paidCredentialScopes map[uuid.UUID]paidCredentialScope
	paidCredentials      map[uuid.UUID]ledger.RuntimeCredentialChanged
	paidAttempts         map[uuid.UUID]paidAttempt
	paidHotLimit         int
	paidChildren         map[uuid.UUID]int
	toolChildren         map[uuid.UUID]int
	loopTurns            map[uuid.UUID]loopTurnState
	dispatchedInputs     map[ledger.Origin]loopDispatchedInput
	loopTools            map[uuid.UUID]loopToolState
	owners               map[uuid.UUID]continuationState
	noticeCursors        map[scopeKey][]ledger.ContinuationNoticeCursor
	maxLoopEffect        uuid.UUID
	maxLoopTool          uuid.UUID
	paidCapabilities     map[string]ledger.Digest
	paidTariffs          map[string]ledger.Digest
	retiredProfiles      map[ledger.Digest]bool
	maxAttempt           uuid.UUID
	maxCredentialVersion uuid.UUID
	book                 budgetBook
	maxCommand           uuid.UUID
	identities           identityMaxima
	through              uint64
	service              serviceProjection
	launcherSeen         bool
	validation           validationProjection
	midturn              map[uuid.UUID]*midTurnRun
	promotions           map[uuid.UUID]promotionRequestState
	taskLists            map[uuid.UUID]taskListState
}

func newProjection() projection {
	return projection{
		agents: map[uuid.UUID]agentState{}, contexts: map[uuid.UUID]uuid.UUID{}, sessions: map[uuid.UUID]uuid.UUID{},
		scopes: map[scopeKey]*scopeState{}, scratches: map[uuid.UUID]scratchState{},
		grants: map[uuid.UUID]grantState{}, tasks: map[uuid.UUID]scopedTaskState{}, work: map[uuid.UUID]scopedWorkState{},
		reviews:   map[uuid.UUID]reviewSlot{},
		folders:   map[uuid.UUID]ledger.ToolRightsFolder{},
		resources: map[uuid.UUID]ResourceRegistrationView{}, domains: map[uuid.UUID]WorkDomainRegistrationView{},
		declarations: map[uuid.UUID]DeclarationView{},
		identities:   newIdentityMaxima(),
		book:         budgetBook{accounts: map[ledger.ScopeKey]budgetAccount{}, preparing: map[ledger.ScopeKey][4]int64{}, paid: map[ledger.PaidScope]paidAccount{}},
		paidRoutes:   map[uuid.UUID]ledger.RuntimePaidRouteConfigured{}, paidCredentialScopes: map[uuid.UUID]paidCredentialScope{},
		paidCredentials: map[uuid.UUID]ledger.RuntimeCredentialChanged{},
		paidAttempts:    map[uuid.UUID]paidAttempt{}, paidChildren: map[uuid.UUID]int{},
		toolChildren: map[uuid.UUID]int{}, loopTurns: map[uuid.UUID]loopTurnState{}, loopTools: map[uuid.UUID]loopToolState{},
		dispatchedInputs: map[ledger.Origin]loopDispatchedInput{},
		owners:           map[uuid.UUID]continuationState{},
		noticeCursors:    map[scopeKey][]ledger.ContinuationNoticeCursor{},
		paidHotLimit:     128,
		paidCapabilities: map[string]ledger.Digest{}, paidTariffs: map[string]ledger.Digest{}, retiredProfiles: map[ledger.Digest]bool{},
		service:    newServiceProjection(),
		online:     newOnlineProjection(),
		validation: newValidationProjection(),
		midturn:    map[uuid.UUID]*midTurnRun{},
		promotions: map[uuid.UUID]promotionRequestState{},
		taskLists:  map[uuid.UUID]taskListState{},
	}
}

// Service owns the private and scoped projections, not the shared colony store.
// Service is the trusted owner/host entrance; BindAgent supplies scoped access.
type Service struct {
	mu            sync.Mutex
	active        sync.WaitGroup
	closed        bool
	poisoned      bool
	closeSignal   chan struct{}
	refreshDone   chan struct{}
	rebuilding    bool
	store         privateStore
	colony        string
	folderHost    folderHost
	folderGate    chan struct{}
	commandSlot   *activeCommand // protected by mu; never held as a lock across I/O
	folderCopies  folderCopies   // Exclusively owned by the holder of folderGate.
	limits        Limits
	deps          serviceDeps
	dirs          directoryDurability
	p             projection
	history       *historyIndex
	gates         map[scopeKey]*scopeGate
	preparing     int
	openedThrough uint64
	reviewSample  int64
	paid          *paidRuntime
	online        onlineRuntime
	loop          *loopRuntime
	loopClosing   bool
	serviceTimer  *serviceTimer
	serviceError  string
	validation    *validationRuntime
	promotion     *promotionRuntime
	// serviceRetained holds live paid service sources whose E append definitely
	// failed. Per-incarnation, in memory only, guarded by Service.mu.
	serviceRetained []servicePaidLive
	// serviceProcessBlocked records that a live workspace call was classified
	// unconfirmed. Per-incarnation, in memory only, guarded by Service.mu.
	serviceProcessBlocked bool
}

func Open(ctx context.Context, store privateStore, colonyDir string, limits Limits) (*Service, Reconciliation, error) {
	return openService(ctx, store, colonyDir, limits, serviceDeps{})
}
func openService(ctx context.Context, store privateStore, colonyDir string, limits Limits, deps serviceDeps) (*Service, Reconciliation, error) {
	return openServiceMode(ctx, store, colonyDir, limits, deps, true)
}

func openServiceMode(ctx context.Context, store privateStore, colonyDir string, limits Limits, deps serviceDeps, complete bool) (*Service, Reconciliation, error) {
	var report Reconciliation
	if store == nil {
		return nil, report, ErrInvalid
	}
	if err := limits.validate(); err != nil {
		return nil, report, err
	}
	colony, err := filepath.Abs(colonyDir)
	if err != nil {
		return nil, report, err
	}
	want, err := os.Stat(filepath.Join(colony, "log"))
	if err != nil {
		return nil, report, err
	}
	actual, err := os.Stat(store.LogDir())
	if err != nil || !os.SameFile(want, actual) {
		return nil, report, ErrNotBound
	}
	if deps.reviewClock == nil {
		deps.reviewClock = func() (int64, error) { return time.Now().UTC().UnixNano(), nil }
	}
	s := &Service{store: store, colony: colony, limits: limits, deps: deps, p: newProjection(), history: newHistoryIndex(), gates: map[scopeKey]*scopeGate{}, closeSignal: make(chan struct{}), promotion: newPromotionRuntime()}
	s.folderGate = make(chan struct{}, 1)
	s.online.init()
	s.folderCopies.limit = folderCopyBytes
	through := store.Durable()
	var checkpoint *ledger.ReadCheckpoint
	if through != s.p.through {
		checkpoint, err = s.readRange(ctx, s.p.through, through, nil, func(c ledger.Commit) error {
			_, err := s.acceptCommitLocked(ctx, c, nil)
			return err
		})
		if err != nil {
			return nil, report, err
		}
	}
	s.openedThrough = s.p.through
	report, err = s.inspectOpen(ctx, complete)
	if err != nil {
		return nil, report, err
	}
	report.Issues = append(report.Issues, s.serviceIntegrityIssues()...)
	report.PendingWork, err = s.pendingWorkViews()
	if err != nil {
		return nil, report, err
	}
	report.PendingPaid, err = s.pendingPaidViews()
	if err != nil {
		return nil, report, err
	}
	report.UnboundCredentials = s.unboundCredentialViews()
	report.PendingLoops = s.p.pendingLoopViews()
	report.ServiceRecovery = s.serviceRecoveryLocked()
	s.history.putCheckpoint(s.openedThrough, checkpoint)
	return s, report, nil
}
func (s *Service) Close() error {
	validationErr := s.StopValidations(context.Background())
	s.mu.Lock()
	s.loopClosing = true
	runtime := s.loop
	timer := s.serviceTimer
	if timer != nil {
		timer.cancel()
	}
	s.mu.Unlock()
	if timer != nil {
		<-timer.done
	}
	var shutdownErr error
	if runtime != nil {
		shutdownErr = runtime.shutdown()
	}
	// An owner restore past its intent still owes a result. Fence admission
	// only after it releases the slot, never while holding Service.mu.
	if s.folderGate != nil {
		s.folderGate <- struct{}{}
	}
	s.mu.Lock()
	first := !s.closed
	s.closed = true
	if first && s.closeSignal != nil {
		close(s.closeSignal)
	}
	if s.paid != nil {
		for _, cancel := range s.paid.exchanges {
			cancel()
		}
	}
	s.mu.Unlock()
	if s.folderGate != nil {
		<-s.folderGate
	}
	if first && s.deps.afterCloseFence != nil {
		s.deps.afterCloseFence()
	}
	s.active.Wait()
	s.mu.Lock()
	s.closePaidLocked()
	bindings := s.online.bindings
	s.online.bindings = nil
	s.history.close()
	s.mu.Unlock()
	for _, b := range bindings {
		if b.credential != nil {
			b.credential.Release()
		}
	}
	return errors.Join(validationErr, shutdownErr)
}
func (s *Service) enter(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.poisoned {
		return ErrPoisoned
	}
	s.active.Add(1)
	return nil
}
func (s *Service) usableLocked(ctx context.Context) error {
	if s.closed {
		return ErrClosed
	}
	if s.poisoned {
		return ErrPoisoned
	}
	return ctx.Err()
}
func (s *Service) bindingLocked(b Binding, creation bool) (submissionIDs, error) {
	a, ok := s.p.agents[b.AgentID]
	if !ok || !validID(b.ContextID) {
		return submissionIDs{}, ErrNotBound
	}
	owner, exists := s.p.contexts[b.ContextID]
	if exists && owner != b.AgentID || !exists && !creation {
		return submissionIDs{}, ErrNotBound
	}
	return submissionIDs{b.AgentID, a.session, b.ContextID}, nil
}
func keyFor(ids submissionIDs, scope string) scopeKey {
	k := scopeKey{agent: ids.agent}
	if scope == "context" {
		k.context = ids.context
	}
	return k
}
func (s *Service) scopePath(ids submissionIDs, scope string) (privateScope, error) {
	s.mu.Lock()
	a, ok := s.p.agents[ids.agent]
	s.mu.Unlock()
	if !ok {
		return privateScope{}, ErrNotBound
	}
	c := ""
	if scope == "context" {
		c = ids.context.String()
	}
	return newPrivateScope(s.colony, a.directory, c, &s.dirs)
}

// acquireScope never waits while holding mu. Its reference keeps the same gate
// alive for readers and publishers, including failed identity creations.
func (s *Service) acquireScope(ctx context.Context, k scopeKey) (func(), error) {
	s.mu.Lock()
	g := s.gates[k]
	if g == nil {
		g = &scopeGate{turn: make(chan struct{}, 1)}
		s.gates[k] = g
	}
	g.users++
	s.mu.Unlock()
	drop := func() {
		s.mu.Lock()
		g.users--
		if g.users == 0 {
			delete(s.gates, k)
		}
		s.mu.Unlock()
	}
	if err := ctx.Err(); err != nil {
		drop()
		return nil, err
	}
	select {
	case g.turn <- struct{}{}:
		return func() { <-g.turn; drop() }, nil
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	}
}
func (s *Service) scopeIssuesLocked(ids submissionIDs, scope string) error {
	for _, k := range []scopeKey{keyFor(ids, "agent"), keyFor(ids, scope)} {
		if st := s.p.scopes[k]; st != nil && len(st.issues) > 0 {
			return st.issues[0]
		}
	}
	return nil
}
func privateConsumption() ledger.Consumption {
	return ledger.Consumption{
		ledger.TypeCommand: {1}, ledger.TypeBodyPin: {1}, ledger.TypeBodyUnpin: {1},
		ledger.TypeRuntimeAgentRegistered: {1}, ledger.TypeRuntimeContextCreated: {1}, ledger.TypePrivateRevision: {1}, ledger.TypeRuntimeCommandReceipt: {1, 2},
		ledger.TypeRuntimeTaskListChanged: {1},
		ledger.TypeWorkspaceRegistered:    {1}, ledger.TypeScratchCreated: {1}, ledger.TypeScratchClosed: {1},
		ledger.TypeRuntimeGrantIssued: {1, 2}, ledger.TypeRuntimeGrantRevoked: {1, 2}, ledger.TypeRuntimeToolRightsReceipt: {1},
		ledger.TypeRuntimeTaskChanged: {1}, ledger.TypeRuntimeCapacityConfigured: {1},
		ledger.TypeRuntimeWorkAdmitted: {1}, ledger.TypeRuntimeWorkDispatched: {1}, ledger.TypeRuntimeWorkEnded: {1}, ledger.TypeRuntimeLocalUsed: {1},
		ledger.TypePrivateScopedRevision: {1}, ledger.TypeRuntimeScopedReceipt: {1},
		ledger.TypeRuntimeReviewRequested: {1}, ledger.TypeRuntimeReviewResult: {1}, ledger.TypeRuntimeReviewReceipt: {1},
		ledger.TypeRuntimePaidRouteConfigured: {1}, ledger.TypeRuntimeCredentialChanged: {1}, ledger.TypeRuntimeSpendConfigured: {1},
		ledger.TypeRuntimePaidReserved: {1}, ledger.TypeRuntimePaidDispatchIntent: {1}, ledger.TypeRuntimePaidResult: {1},
		ledger.TypeRuntimePaidOverrunAcknowledged: {1}, ledger.TypeRuntimePaidReceipt: {1},
		ledger.TypeRuntimeResourceRegistered: {1}, ledger.TypeRuntimeWorkDomainRegistered: {1},
		ledger.TypeRuntimeDeclarationChanged: {1}, ledger.TypeRuntimeRegistrationReceipt: {1},
		ledger.TypePrivateTurnRevision: {1}, ledger.TypeRuntimeTurnBound: {1},
		ledger.TypeRuntimeToolStarted: {1}, ledger.TypeRuntimeToolResult: {1},
		ledger.TypeRuntimeFolderChangeIntended: {1}, ledger.TypeRuntimeFolderChangeResult: {1},
		ledger.TypeRuntimeCommandRequested: {1}, ledger.TypeRuntimeCommandReturning: {1}, ledger.TypeRuntimeCommandEnded: {1},
		ledger.TypeRuntimeOnlineServiceChanged: {1}, ledger.TypeRuntimeOnlineActionRequested: {1}, ledger.TypeRuntimeOnlineActionEnded: {1},
		ledger.TypeRuntimeTurnResult: {1}, ledger.TypeRuntimeLoopReceipt: {1},
		ledger.TypeRuntimeContinuationChanged: {1}, ledger.TypeRuntimeContinuationReceipt: {1},
		ledger.TypeRuntimeEligibilityChanged: {1}, ledger.TypeRuntimeEligibilityReceipt: {1},
		ledger.TypeRuntimeServiceObserved: {1}, ledger.TypeRuntimeServiceCauseChanged: {1},
		ledger.TypeRuntimeServiceAgentChanged: {1}, ledger.TypeRuntimeServiceOutageNotice: {1},
		ledger.TypeRuntimeServiceReceipt: {1},
		ledger.TypeLauncherCommandBound:  {1}, ledger.TypeLauncherCommandReceipt: {1},
		ledger.TypeValidationCheckDefined: {1}, ledger.TypeValidationRequested: {1},
		ledger.TypeValidationRequestChanged: {1}, ledger.TypeValidationAttemptQueued: {1},
		ledger.TypeValidationAttemptStarted: {1}, ledger.TypeValidationAttemptFinished: {1},
		ledger.TypeValidationEvidence: {1}, ledger.TypeValidationRequestEnded: {1},
		ledger.TypeValidationVisibilityChanged: {1}, ledger.TypeValidationHookRefused: {1},
		ledger.TypeValidationReceipt: {1},
		ledger.TypePromotionAdmitted: {1}, ledger.TypePromotionReceipt: {1},
		ledger.TypeGenerationDerived: {1}, ledger.TypeFinalizationIntended: {1},
		ledger.TypePromotionAccepted: {1}, ledger.TypePromotionNoChange: {1}, ledger.TypePromotionFailed: {1},
	}
}
func isPrivateType(r ledger.Draft) bool {
	return r.Type == ledger.TypeRuntimeAgentRegistered || r.Type == ledger.TypeRuntimeContextCreated || r.Type == ledger.TypePrivateRevision || r.Type == ledger.TypeRuntimeCommandReceipt && r.TypeVersion == 1
}
func (s *Service) releasePreparation() { s.mu.Lock(); s.preparing--; s.mu.Unlock() }
func inconsistent(seq uint64, reason string) error {
	return &InconsistencyError{Sequence: seq, Reason: reason}
}
