//go:build !windows

package validation

import "context"

func (r *Runner) seedGoCache(context.Context, string, Attempt) (bool, error) {
	return true, ErrUnsupported
}
