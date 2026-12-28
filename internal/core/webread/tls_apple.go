//go:build darwin || ios

package webread

import "crypto/tls"

// A nil configuration refuses HTTPS before lookup. Go's Apple verifier
// does not expose a way to disable network retrieval of missing issuers.
func serverTLS(string) *tls.Config { return nil }
