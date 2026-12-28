package ledger

import "fmt"

// TypeVersion names one version of a record type.
type TypeVersion struct {
	Type    string
	Version int
}

// Catalogue is a set of record type versions that a writer may append.
type Catalogue struct {
	set map[TypeVersion]bool
}

// NewCatalogue returns the catalogue of tvs. Every type must match the type
// grammar, every version must be at least 1, and no entry may repeat.
func NewCatalogue(tvs ...TypeVersion) (Catalogue, error) {
	set := make(map[TypeVersion]bool, len(tvs))
	for _, tv := range tvs {
		switch {
		case !validType(tv.Type):
			return Catalogue{}, fmt.Errorf("ledger: catalogue type %q does not match the type grammar", tv.Type)
		case tv.Version < 1:
			return Catalogue{}, fmt.Errorf("ledger: catalogue type %s version %d is below 1", tv.Type, tv.Version)
		case set[tv]:
			return Catalogue{}, fmt.Errorf("ledger: catalogue repeats type %s version %d", tv.Type, tv.Version)
		}
		set[tv] = true
	}
	return Catalogue{set: set}, nil
}

// Contains reports whether tv is in the catalogue.
func (c Catalogue) Contains(tv TypeVersion) bool { return c.set[tv] }

// Defined returns the record type versions this contract version defines,
// F0's catalogue: TypeCommand, TypeBodyPin, TypeBodyUnpin and
// TypeBodiesCollected; and the F2-05 additions:
// TypeWorkspaceRegistered, TypeCaptureInputsPinned, TypeScratchCreated and
// TypeScratchClosed; and ticket 06's part of F2, frozen (D118):
// TypePromotionAdmitted, TypeGenerationDerived and
// TypePromotionFailed; and ticket 07's part of F2, frozen (D119):
// TypeScratchChanged and TypeScratchMergeBack; and ticket 08's part of F2,
// frozen (D123): TypeFinalizationIntended,
// TypePromotionAccepted and TypePromotionNoChange; and ticket 09's part of F2,
// frozen (D124): TypePolicyActivationRequested,
// TypePolicyActivationHoldChanged, TypePolicyActivationEnded and
// TypePolicyActivated; and F-U3-61, ticket 61's part and U3's first producer
// family, frozen (D130): TypeGraphAnalysisStarted, TypeGraphAnalysisProgress,
// TypeGraphDeltaChunk and TypeGraphVersionCommitted; and F3-10, frozen
// (D139): TypeRuntimeAgentRegistered, TypeRuntimeContextCreated,
// TypePrivateRevision and TypeRuntimeCommandReceipt; and F3-11, frozen
// (D140): TypeRuntimeGrantIssued, TypeRuntimeGrantRevoked,
// TypeRuntimeTaskChanged, TypeRuntimeCapacityConfigured, TypeRuntimeWorkAdmitted,
// TypeRuntimeWorkDispatched, TypeRuntimeWorkEnded, TypeRuntimeLocalUsed,
// TypePrivateScopedRevision and TypeRuntimeScopedReceipt; and F3-12, frozen
// (D144): TypeRuntimeReviewRequested, TypeRuntimeReviewResult and
// TypeRuntimeReviewReceipt; and F3-13, frozen (D148):
// TypeRuntimePaidRouteConfigured, TypeRuntimeCredentialChanged,
// TypeRuntimeSpendConfigured, TypeRuntimePaidReserved,
// TypeRuntimePaidDispatchIntent, TypeRuntimePaidResult,
// TypeRuntimePaidOverrunAcknowledged and TypeRuntimePaidReceipt; and F3-139,
// frozen (D154): TypeRuntimeResourceRegistered,
// TypeRuntimeWorkDomainRegistered, TypeRuntimeDeclarationChanged and
// TypeRuntimeRegistrationReceipt; and F3-15, frozen (D165):
// TypePrivateTurnRevision, TypeRuntimeTurnBound, TypeRuntimeToolStarted,
// TypeRuntimeToolResult, TypeRuntimeTurnResult and TypeRuntimeLoopReceipt;
// and F3-16, frozen (D169): TypeRuntimeContinuationChanged
// and TypeRuntimeContinuationReceipt; and F3-90, frozen (D174):
// TypeRuntimeEligibilityChanged and TypeRuntimeEligibilityReceipt; and F3-91,
// frozen (D175): TypeRuntimeServiceObserved,
// TypeRuntimeServiceCauseChanged, TypeRuntimeServiceAgentChanged,
// TypeRuntimeServiceOutageNotice and TypeRuntimeServiceReceipt.
// F3-91 adds five entries to the preceding families, each at version 1.
// It never contains a type in the reserved fixture namespace.
// F3-150 adds TypeRuntimeSetupApplied and TypeRuntimeSetupReceipt at version 1,
// frozen (D187).
// F7-30 adds TypeLauncherCommandBound and TypeLauncherCommandReceipt at
// version 1, frozen (D188).
// F4-17 adds eleven version-1 validation types, frozen (D189).
// F4-152 adds six version-1 validation types, frozen (D192).
// F2-20 adds TypePromotionReceipt at version 1, frozen (D196).
// F3-160 adds TypeRuntimeGrantIssued and TypeRuntimeGrantRevoked at version 2
// and TypeRuntimeToolRightsReceipt at version 1, frozen (D207).
// F3-166 adds TypeRuntimeTaskListChanged at version 1 and
// TypeRuntimeCommandReceipt at version 2, frozen (D208).
// F3-163 adds TypeRuntimeFolderChangeIntended and TypeRuntimeFolderChangeResult
// at version 1, frozen (D211).
// F3-164 adds TypeRuntimeCommandRequested, TypeRuntimeCommandReturning
// and TypeRuntimeCommandEnded at version 1, frozen (D212).
// F3-165 adds TypeRuntimeOnlineServiceChanged, TypeRuntimeOnlineActionRequested
// and TypeRuntimeOnlineActionEnded at version 1, frozen (D215).
func Defined() Catalogue {
	return Catalogue{set: map[TypeVersion]bool{
		{TypeCommand, 1}:                        true,
		{TypeBodyPin, 1}:                        true,
		{TypeBodyUnpin, 1}:                      true,
		{TypeBodiesCollected, 1}:                true,
		{TypeWorkspaceRegistered, 1}:            true,
		{TypeCaptureInputsPinned, 1}:            true,
		{TypeScratchCreated, 1}:                 true,
		{TypeScratchClosed, 1}:                  true,
		{TypePromotionAdmitted, 1}:              true,
		{TypeGenerationDerived, 1}:              true,
		{TypePromotionFailed, 1}:                true,
		{TypeScratchChanged, 1}:                 true,
		{TypeScratchMergeBack, 1}:               true,
		{TypeFinalizationIntended, 1}:           true,
		{TypePromotionAccepted, 1}:              true,
		{TypePromotionNoChange, 1}:              true,
		{TypePolicyActivationRequested, 1}:      true,
		{TypePolicyActivationHoldChanged, 1}:    true,
		{TypePolicyActivationEnded, 1}:          true,
		{TypePolicyActivated, 1}:                true,
		{TypeGraphAnalysisStarted, 1}:           true,
		{TypeGraphAnalysisProgress, 1}:          true,
		{TypeGraphDeltaChunk, 1}:                true,
		{TypeGraphVersionCommitted, 1}:          true,
		{TypeRuntimeAgentRegistered, 1}:         true,
		{TypeRuntimeContextCreated, 1}:          true,
		{TypePrivateRevision, 1}:                true,
		{TypeRuntimeCommandReceipt, 1}:          true,
		{TypeRuntimeGrantIssued, 1}:             true,
		{TypeRuntimeGrantRevoked, 1}:            true,
		{TypeRuntimeTaskChanged, 1}:             true,
		{TypeRuntimeCapacityConfigured, 1}:      true,
		{TypeRuntimeWorkAdmitted, 1}:            true,
		{TypeRuntimeWorkDispatched, 1}:          true,
		{TypeRuntimeWorkEnded, 1}:               true,
		{TypeRuntimeLocalUsed, 1}:               true,
		{TypePrivateScopedRevision, 1}:          true,
		{TypeRuntimeScopedReceipt, 1}:           true,
		{TypeRuntimeReviewRequested, 1}:         true,
		{TypeRuntimeReviewResult, 1}:            true,
		{TypeRuntimeReviewReceipt, 1}:           true,
		{TypeRuntimePaidRouteConfigured, 1}:     true,
		{TypeRuntimeCredentialChanged, 1}:       true,
		{TypeRuntimeSpendConfigured, 1}:         true,
		{TypeRuntimePaidReserved, 1}:            true,
		{TypeRuntimePaidDispatchIntent, 1}:      true,
		{TypeRuntimePaidResult, 1}:              true,
		{TypeRuntimePaidOverrunAcknowledged, 1}: true,
		{TypeRuntimePaidReceipt, 1}:             true,
		{TypeRuntimeResourceRegistered, 1}:      true,
		{TypeRuntimeWorkDomainRegistered, 1}:    true,
		{TypeRuntimeDeclarationChanged, 1}:      true,
		{TypeRuntimeRegistrationReceipt, 1}:     true,
		{TypePrivateTurnRevision, 1}:            true,
		{TypeRuntimeTurnBound, 1}:               true,
		{TypeRuntimeToolStarted, 1}:             true,
		{TypeRuntimeToolResult, 1}:              true,
		{TypeRuntimeTurnResult, 1}:              true,
		{TypeRuntimeLoopReceipt, 1}:             true,
		{TypeRuntimeContinuationChanged, 1}:     true,
		{TypeRuntimeContinuationReceipt, 1}:     true,
		{TypeRuntimeEligibilityChanged, 1}:      true,
		{TypeRuntimeEligibilityReceipt, 1}:      true,
		{TypeRuntimeServiceObserved, 1}:         true,
		{TypeRuntimeServiceCauseChanged, 1}:     true,
		{TypeRuntimeServiceAgentChanged, 1}:     true,
		{TypeRuntimeServiceOutageNotice, 1}:     true,
		{TypeRuntimeServiceReceipt, 1}:          true,
		{TypeLauncherCommandBound, 1}:           true,
		{TypeLauncherCommandReceipt, 1}:         true,
		{TypeValidationCheckDefined, 1}:         true,
		{TypeValidationRequested, 1}:            true,
		{TypeValidationRequestChanged, 1}:       true,
		{TypeValidationAttemptQueued, 1}:        true,
		{TypeValidationAttemptStarted, 1}:       true,
		{TypeValidationAttemptFinished, 1}:      true,
		{TypeValidationEvidence, 1}:             true,
		{TypeValidationRequestEnded, 1}:         true,
		{TypeValidationVisibilityChanged, 1}:    true,
		{TypeValidationHookRefused, 1}:          true,
		{TypeValidationReceipt, 1}:              true,

		// F3-150, frozen (D187).
		{TypeRuntimeSetupApplied, 1}: true,
		{TypeRuntimeSetupReceipt, 1}: true,

		// F4-152, frozen (D192).
		{TypeValidationMidTurnRequested, 1}:     true,
		{TypeValidationMidTurnCaptured, 1}:      true,
		{TypeValidationMidTurnCheckStarted, 1}:  true,
		{TypeValidationMidTurnCheckFinished, 1}: true,
		{TypeValidationMidTurnEnded, 1}:         true,
		{TypeValidationMidTurnReceipt, 1}:       true,

		// F2-20, frozen (D196).
		{TypePromotionReceipt, 1}: true,

		// F3-160, frozen (D207).
		{TypeRuntimeGrantIssued, 2}:       true,
		{TypeRuntimeGrantRevoked, 2}:      true,
		{TypeRuntimeToolRightsReceipt, 1}: true,

		// F3-166, frozen (D208).
		{TypeRuntimeTaskListChanged, 1}: true,
		{TypeRuntimeCommandReceipt, 2}:  true,

		// F3-163, frozen (D211).
		{TypeRuntimeFolderChangeIntended, 1}: true,
		{TypeRuntimeFolderChangeResult, 1}:   true,

		// F3-164, frozen (D212).
		{TypeRuntimeCommandRequested, 1}: true,
		{TypeRuntimeCommandReturning, 1}: true,
		{TypeRuntimeCommandEnded, 1}:     true,

		// F3-165, frozen (D215).
		{TypeRuntimeOnlineServiceChanged, 1}:  true,
		{TypeRuntimeOnlineActionRequested, 1}: true,
		{TypeRuntimeOnlineActionEnded, 1}:     true,
	}}
}
