//go:build !windows

package validation

import (
	"context"
	"time"
)

type goSeedResult struct {
	closed bool
}

func (r *Runner) seedGoCache(context.Context, string, string, time.Duration, Attempt) (goSeedResult, error) {
	return goSeedResult{closed: true}, ErrUnsupported
}
