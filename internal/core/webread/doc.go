// Package webread fetches one untrusted page. The caller grants access to
// exact origins or to public sites. It checks each hop before lookup and again
// on the checked connection before sending the GET. No authorization callback
// outlives Read. The caller must recheck authority before disclosing the page.
// A request already sent cannot be recalled.
//
// Only an exact listing can reach a nonpublic literal or localhost (127.0.0.1).
// Every other name, even an exact listing, must have only public answers. One
// absolute lookup selects one numeric peer; there is no fallback, proxy, cookie
// jar, credential, connection reuse or automatic redirect. HTTPS uses system
// roots and the site's host name. The response must be uncompressed text.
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
