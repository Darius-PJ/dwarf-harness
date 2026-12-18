//go:build !windows

package validation

import (
	"context"
	"time"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

type goSeedResult struct {
	closed bool
}

func (r *Runner) seedGoCache(context.Context, string, string, time.Duration, Attempt) (goSeedResult, error) {
	return goSeedResult{closed: true}, ErrUnsupported
}

func SeedFallbacks() []SeedFallback { return nil }
func StorageKeys(ledger.EnvironmentSpec) (seed, converter string, err error) {
	return "", "", ErrUnsupported
}
