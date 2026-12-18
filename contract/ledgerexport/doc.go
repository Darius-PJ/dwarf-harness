// Package ledgerexport defines the versioned Draft owner evidence format
// dwarf-harness/ledger-export, version 1. It is not a ledger, a backup, a replay
// input, a spend fold, or a frozen contract for another roadmap to consume.
// A change to the emitted schema or disclosure policy requires a new version;
// readers refuse unknown versions. The v1 golden is testdata/v1/export.jsonl.
//
// # Framing and integrity
//
// Each line is one UTF-8 JSON object followed by LF, at most 2 MiB including LF.
// Objects have closed, case-sensitive member sets; duplicate keys, null optional
// members, invalid integers, CR framing and trailing bytes are rejected. Only a
// record's required payload member may be null. UUIDs are nonzero version 7;
// SHA-256 strings are 64 lowercase hexadecimal digits. Integer sequences and
// counts are uint64, event time and selector bounds are signed nanoseconds.
//
// A header is first: kind=header, format, version, colony_id, through_sequence,
// selector, mode (ordinary or diagnostic), and redacted=true. Selector is either
// {kind:agent,agent_id,from?,until?}, with inclusive from and exclusive until,
// or {kind:turn|task|landing,id}. Both scans use the one acknowledged height H.
//
// Records follow in source sequence order. Their required members are kind,
// sequence, source_record_hash, source_commit_id, source_commit_first,
// source_commit_last, role (selected or support), type, type_version,
// event_time_ns, payload and withheld. Recorded envelope agent_id, session_id,
// context_id, turn_id and operation_id are optional. Support records additionally
// carry support_for_sequence, the first selected direct dependant. Full source
// commit companions are emitted and the decoder checks contiguous companions
// and consistent commit bounds/identity. Source hashes identify original ledger
// records; projected bytes do not reproduce those hashes or become ledger data.
//
// Payload is a closed operational projection with one optional member, facts.
// Facts carry the typed identities, operation/status/reason tokens, check/test
// names and recorded counts defined by Fact, not arbitrary ledger JSON. Optional
// facts members absent from the source remain absent. Intentionally withheld
// payload members are explained by {field,reason} entries: field is a pointer
// relative to payload (empty means the whole payload); /support marks unavailable
// direct provenance, not a fabricated payload field. Ordinary mode forbids
// changed_path and workspace_path. Unconsumed records retain their envelopes with
// payload:null and [{field:"",reason:"unsupported_payload"}]; their body_refs
// are not described. Source-typed references are described only when their size
// is recorded. No opaque or credential-source object is opened to learn a size.
//
// Selection retains only selected records' direct typed dependency identities
// and explicit source sequences, at most 65,536, not a table of all history and
// not a transitive closure. The producer's closed defining-record table lives in
// inspection/export.go. Unknown families add no dependencies. A missing defining
// record before H is recorded by the footer's support_unavailable count, never
// inferred from current configuration. Agent attribution also has the existing
// bounded context-origin map; ID selections do not build that map. All selectors
// retain the timeline projector's bounded concurrently-open joins. In ordinary
// mode every coarse sealed record exports only its coarse projected row, with
// no descriptors and no payload-derived support. Its own defining identities
// remain usable as support, and its direct needs come only from the coarse row.
// A chosen selector naming that row counts as found without disclosing whether
// the artifact exists. Diagnostic export is an explicit owner audit. In both
// modes the credential veto applies to exported row payloads and chosen bodies,
// not to descriptors, which carry metadata including digests and sizes.
//
// A body's descriptor immediately follows its record, in reference_index order:
// kind=body, source_sequence, reference_index, storage (body or context_object),
// source_sha256, source_bytes and status. For body storage, reference_index is the
// index in the original sorted body_refs. Source-typed private context objects
// follow that range in field order: turn input/policy/render, tool argument or
// result, turn final, task description, paid input or evidence/messages. Their
// descriptors are metadata only, always not_selected, without exported content.
// Shared body digests have one descriptor even when several artifact kinds name
// that reference. Owner selectors are {source_sequence,artifact}, not indexes;
// only recorded events/stdout/stderr can be chosen. Ambiguous kinds refuse.
//
// Included/redacted descriptors also require encoding (utf8, json or base64),
// exported_sha256 and exported_bytes. Encoding describes the reassembled bytes
// (json includes the recorded JSON-lines events stream). Body_chunk lines carry
// source_sequence, reference_index, zero-based ordinal and base64 data; each
// decoded chunk is at most 16 KiB. Exported size and digest are checked across all
// chunks before the next descriptor/record/footer. A redacted cut events body
// omits an incomplete final line. Other statuses carry no encoding, exported
// hash/size or chunks: not_selected, artifact_unavailable, artifact_missing,
// artifact_corrupt, credential_guard_unavailable, unsupported_body,
// content_withheld, withheld_local_content, sealed. Ordinary exports include no
// body bytes, even if a descriptor attempts to label them redacted. The sealed
// body-status and withheld-reason tokens remain declared as reserved withholding
// vocabulary for format consumers, rather than emitted representations. This
// producer emits neither: a coarse sealed record deliberately has no descriptor.
//
// The last line is required: kind=footer, records, bodies_included,
// bodies_withheld, support_unavailable, bytes_before_footer, content_sha256 and
// complete=true. Included counts included/redacted descriptors; withheld counts
// every other descriptor. The size/hash cover every exact preceding byte,
// including LF, but exclude the footer. Record/body counts and exact-byte
// size/hash are independently checked; support_unavailable is the producer's
// bounded source-derived count, not reconstructable from a redacted file.
// Missing footer means incomplete, including disconnects and interrupted writes.
// No bytes or second footer may follow it.
//
// # Disclosure and file ownership
//
// The host uses the same typed ledger projector as owner pages, with the resident
// credential veto in both export modes. Events also pass decoded-output vetoes
// in both recorded and diagnostic reassembly order. This is not a general secret
// scrubber: revoked/released versions and secrets never held by the host cannot
// be recognized. An unavailable credential guard withholds content. Setup has
// its sole typed projector in setup; credential locators/settings are not copied.
// Paid records carry allow-listed recorded identities, never derived balances,
// holds, costs or totals. Live spend/task/storage rows and startup summaries are
// not ledger records and are never exported.
//
// The launcher codec checks transport chunks structurally only: shape, ordinal,
// bounds and separation from other inspection rows. Format and ordinary-mode
// checks belong to this Encoder on the host and the independent streaming
// Validator in the view. Transport data chunks are at most 32 KiB, replies at
// most 128 KiB, pulled by inspect.next. File writers retain incomplete lines past
// Validator.ValidatedBytes; a failed chunk is never written, including a local
// path split across two transport chunks. The view also binds the header's mode,
// height and selector to its request. A header cannot escalate an ordinary file.
//
// The destination never crosses the host RPC boundary. The view resolves its
// parent, excludes managed colony storage, and creates with O_CREATE|O_EXCL and
// mode 0600; it never overwrites, renames or deletes a destination. Windows privacy
// depends on inherited directory ACLs: choose a private directory. Diagnostic
// export requires both the explicit request flag and this connection's enabled
// mode. Ordinary export stays ordinary even while that mode is enabled.
//
// The view syncs the prefix before writing the separately delivered footer, then
// syncs and closes the file before acknowledging success. A Sync/Close failure
// is an I/O failure, never success; a footer is a structural completeness marker,
// not independent evidence of durability if the final Sync or Close failed.
package ledgerexport
