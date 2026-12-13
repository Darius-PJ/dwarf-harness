//go:build !windows

package agents

import "testing"

func TestPromotionGateUnavailableUnsupported(t *testing.T) {
	t.Parallel()
	f, registered, store := promotionUnavailableFixture(t, true)
	promotionUnavailable(t, f, registered, store, "unsupported_platform")
}
