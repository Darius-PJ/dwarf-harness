package agents

import (
	"bytes"

	"github.com/Darius-PJ/dwarf-harness/internal/core/credentials"
)

// Snapshot pointers under mu and borrow individually outside it. A concurrent
// release fails closed. Disconnect defers Release while an exchange is active,
// including when that exchange rechecks its own credential here.
func (s *Service) serviceSecretsLocked() []*credentials.Secret {
	var out []*credentials.Secret
	for _, b := range s.online.bindings {
		if b.credential != nil {
			out = append(out, b.credential)
		}
	}
	return out
}
func (s *Service) containsCredential(includePaid bool, match func([]byte) bool) bool {
	s.mu.Lock()
	values := s.serviceSecretsLocked()
	if includePaid && s.paid != nil {
		for _, v := range s.paid.secrets {
			values = append(values, v)
		}
	}
	s.mu.Unlock()
	for _, v := range values {
		found := false
		if v == nil || v.WithBytes(func(b []byte) error { found = match(b); return nil }) != nil || found {
			return true
		}
	}
	return false
}
func (s *Service) onlineReflected(raw []byte) bool {
	return s.containsCredential(true, func(b []byte) bool { return bytes.Contains(raw, b) || paidContainsSecret(raw, b) })
}
func (s *Service) serviceEcho(raw []byte) bool {
	return s.containsCredential(false, func(b []byte) bool { return bytes.Contains(raw, b) || paidContainsSecret(raw, b) })
}
