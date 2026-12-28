//go:build !windows && !darwin && !ios

package webread

import "crypto/tls"

func serverTLS(host string) *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host, NextProtos: []string{"http/1.1"}}
}
