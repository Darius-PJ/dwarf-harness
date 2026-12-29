//go:build !windows

package validation

import (
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

func SeedFallbacks() []SeedFallback { return nil }
func StorageKeys(ledger.EnvironmentSpec) (seed, converter string, err error) {
	return "", "", ErrUnsupported
}
