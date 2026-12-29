// Package webread fetches one untrusted page. The caller grants access to
// exact origins or to public sites. It checks each hop before lookup and again
// on the checked connection before sending the GET. No authorization callback
// outlives Read. The caller must recheck authority before disclosing the page.
// A request already sent cannot be recalled.
//
// Exchange makes a single authenticated HTTPS request on the same verified
// connection path. The caller owns the exact endpoint and protocol headers.
//
// Only an exact listing can reach a nonpublic literal or localhost (127.0.0.1).
// Every other name, even an exact listing, must have only public answers. One
// absolute lookup selects one numeric peer; there is no fallback, proxy, cookie
// jar, connection reuse or automatic redirect. Read never sends credentials
// and requires uncompressed text.
//
// Page.Text turns HTML into plain text without fetching any links. It shows
// HTTP and HTTPS targets relative to the final page address as absolute URLs.
// Extracted text has the same 2 MiB bound as the body. An address is omitted
// if it would crowd out the remaining page bytes or a final omission notice.
// The page's words take priority; expanded text is cut only at a UTF-8 boundary.
//
// Certificate verification must not contact an address named by a certificate.
// On Windows we reject cross-certificate distribution points before calling
// the system chain engine, disable issuer fetching, then verify the chain and
// site name in Go against only the root Windows chose. Missing intermediates
// must already be available locally. Windows may update its own root list
// from Microsoft. On macOS and iOS we refuse HTTPS before lookup because the
// system verifier can fetch issuers. Elsewhere Go verifies with system roots.
//
// The closed blocks in address.go were checked against the IANA IPv4 and IPv6
// Special-Purpose Address Registries on 2026-12-28. This is deliberately more
// restrictive than global reachability: no anycast exceptions within blocked
// ranges, no NAT64, and no addresses on locally attached networks. Without a
// usable interface snapshot no address counts as public.
//
// This policy does not defend against a compromised network or resolver, or
// control what an agent puts in an address. DNS sees the name, the server sees
// the path and query, and HTTP sends them in the clear.
package webread
