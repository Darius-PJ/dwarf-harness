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
// Accepted mutations outlive the submitting connection. Closing a view releases
// its waits and subscriptions without stopping its turn.
//
// The draft decoder closes malformed frames, including malformed known-operation
// arguments, with protocol_error. Unknown operations and binding/command/expected
// presence errors are per-request refusals and keep the connection usable.
// Each view has at most 128 combined RPC, wait, subscription and output entries.
// Event pages and text parts use back-pressure; snapshot parts precede deltas.
// A gap or oversized delta ends that subscription for explicit reattachment.
// A full control queue or native write timeout detaches only the slow view.
package host
