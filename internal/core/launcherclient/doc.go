// Package launcherclient implements session.Session over one authenticated
// owner-local launcher connection supplied by the executable. It owns framing
// order, RPC routing and provisional text subscriptions, not a colony Store,
// native supervisor or credential source. Closing the client detaches only;
// Shutdown is the separate, explicit lifecycle request.
// Closing an agent view cancels only its calls and ends its local text streams
// with ErrClosed, not the shared Client. Stream entries remain until text_end,
// so late deltas are ignored rather than killing sibling views. Registration
// from part zero observes the same view lifetime. Host-side resources remain
// until connection closure; there is no session.close operation.
//
// One write mutex covers request encoding, decoder registration and sequence
// allocation. The reader routes replies independently of wait calls and text
// consumers. Each text queue is bounded; a gap or overflow requires reattachment
// rather than dropping text and pretending its provisional suffix is complete.
// Only a reattach_required text_end maps to ErrReattachRequired; other non-ok
// ends retain their response code. cursor_gap matches session.ErrCursorGap.
//
// Do requires the caller's exact Expected on the three launcher-bind mutations
// and rejects it on every other operation. It never obtains a substitute
// revision, invents a retry ID or automatically resends. Response codes govern
// mutation interpretation even when an in_progress reply already contains a
// resolved projection. Unresolved bound results remain unresolved to callers.
// Native-receipt validation operations keep their command IDs and have no F7
// expectation; their native receipts, not connection RAM, govern retry safety.
// Every MutationResult also returns a MutationView in CommandResult.Data,
// including non-ok replies and ok-but-unresolved replies. HeldResult retains
// its EligibilityView instead; data never overrides the response error.
//
// promotion.prepare is a passive session read. Do rejects a reply whose
// attempt_state presence differs from the request's attempt. It forwards
// require_idle only on promotion.request, never inferring it from a read.
//
// Event pages preserve through_seq and all origin IDs. Paging an advanced page
// replaces its unused token at the host; only a caught-up page waits, consuming
// its final token. Frozen record payloads pass their contract/ledger decoders;
// validation projections map every native member, including released failure
// details and the three-member sealed/obsolete form. Refusal text is built by
// the executable from the response code and bounded typed detail, never from
// raw transport or host errors.
//
// Sessions returns all enabled rows at one ledger height, with the health
// reported by the final page. A stale page discards the whole attempt before
// restarting; a failed listing returns no partial result.
//
// Snapshot collects all whole-row response parts in the existing pending call.
// The decoder checks part order, one common height and row/view consistency.
// Conversion checks the bound agent/session and frozen last-turn payload's ID,
// reusing the context and validation conversions. Only a complete, consistent
// value is returned, with non-nil context, turn and validation slices. Any
// refusal or conversion error returns no height and cannot advance a cursor.
package launcherclient
