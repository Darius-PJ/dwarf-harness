// Package host composes and owns one colony's detached Core. A candidate takes
// the existing ledger writer Claim before publishing an owner-authenticated
// endpoint. Composition orders store, agents, workspace, loop reconciliation,
// credentials and turn-loop enabling. Separately callable stages support direct
// owner commands without enabling the loop. Probe has no recovery/start effects.
//
// Connections expose booting, recovering, ready, quiescing and stopped; closing
// a connection never drains Core. Shutdown is an incarnation-bound RAM claim,
// not an F7 record. Under the same lifecycle gate, quiescing refuses new
// mutations and waits for accepted submissions before draining agents,
// workspace and Store. An unconfirmed close is never reported as stopped.
// Discovery and the Unix listener name are retired before the final linger.
//
// Session rows expose only Core's enabled bindings. Native peer authentication,
// not JSON identity, supplies the owner principal. F7 bindings and native
// witnesses establish durable command state; the host's request-ID claim
// prevents concurrent dispatch, but neither it nor an IPC ACK is a receipt.
// Accepted mutations outlive the submitting connection. Closing a connection
// releases its waits and subscriptions without stopping its turns; closing a
// client-side agent view alone does not retire those host resources.
//
// The draft decoder closes malformed frames, including malformed known-operation
// arguments, with protocol_error. Unknown operations and binding/command/expected
// presence errors are per-request refusals and keep the connection usable.
// Each view has at most 128 combined RPC, wait, subscription and output entries.
// Stream output waits at the 64-slot allowance, reserving the rest for replies;
// standing waits and subscriptions can occupy that allowance and stall output.
// Reaching the 128-entry cap detaches the view. Text snapshot parts precede
// deltas. Native text overflow and index holes end with reattach_required;
// oversized deltas and other failures retain their own codes. Future and
// mid-commit event cursors answer cursor_gap after limit validation.
// A full control queue or native write timeout detaches only the slow view.
//
// session.snapshot uses the enabled-binding gate and captures one native value.
// Whole context rows are packed within the frame and row bounds, with the same
// height in every part. Frozen last-turn payloads use their native codecs and
// validation rows reuse the status conversion. Every part is encode-checked
// before the first is queued; an indivisible row answers too_large, and an
// inconsistent native snapshot answers unavailable. Any failure returns no
// snapshot or height. The RPC holds its existing slot until the final part is
// written, and connection detach cancels the read, not accepted mutations.
package host
