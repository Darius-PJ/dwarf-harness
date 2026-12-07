// Package launcherclient implements session.Session over one authenticated
// owner-local launcher connection supplied by the executable. It owns framing
// order, RPC routing and provisional text subscriptions, not a colony Store,
// native supervisor or credential source. Closing the client detaches only;
// Shutdown is the separate, explicit lifecycle request.
//
// One write mutex covers request encoding, decoder registration and sequence
// allocation. The reader routes replies independently of wait calls and text
// consumers. Each text queue is bounded; a gap or overflow requires reattachment
// rather than dropping text and pretending its provisional suffix is complete.
//
// Do requires the caller's exact Expected on the three launcher-bind mutations
// and rejects it on every other operation. It never obtains a substitute
// revision, invents a retry ID or automatically resends. Response codes govern
// mutation interpretation even when an in_progress reply already contains a
// resolved projection. Unresolved bound results remain unresolved to callers.
// Native-receipt validation operations keep their command IDs and have no F7
// expectation; their native receipts, not connection RAM, govern retry safety.
//
// Event pages preserve through_seq and all origin IDs. Paging an advanced page
// replaces its unused token at the host; only a caught-up page waits, consuming
// its final token. Frozen record payloads pass their contract/ledger decoders;
// validation projections map every native member, including released failure
// details and the three-member sealed/obsolete form. Refusal text is built by
// the executable from the response code and bounded typed detail, never from
// raw transport or host errors.
package launcherclient
