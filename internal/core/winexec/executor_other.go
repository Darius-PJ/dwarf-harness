//go:build !windows

package winexec

import (
	"context"
	"errors"
	"uuid"
)

// ErrCloseFailed marks a new handle or lock release failure in Close.
var ErrCloseFailed = errors.New("winexec: close failed")

// Executor has no native implementation on this platform.
type Executor struct{}

// Open refuses unsupported platforms without creating filesystem resources.
func Open(context.Context, string) (*Executor, error) { return nil, ErrUnsupported }

// Run refuses unsupported platforms without admitting a request.
func (*Executor) Run(context.Context, Request) (Receipt, error) { return Receipt{}, ErrUnsupported }

// Close reports the absence of a supported native executor.
func (*Executor) Close() error { return ErrUnsupported }

func OpenExisting(context.Context, string, uuid.UUID) (Recovery, error) {
	return Recovery{}, ErrUnsupported
}
func (*Executor) Identity() (uuid.UUID, error) { return uuid.UUID{}, ErrUnsupported }

type commandTarget struct{ image string }

func PrepareCommand(string, uuid.UUID, string) (Command, error) { return Command{}, ErrUnsupported }
func (Command) Run(context.Context) (Receipt, error)            { return Receipt{}, ErrUnsupported }
func RecoverCommand(context.Context, string, uuid.UUID) (Recovery, error) {
	return Recovery{}, ErrUnsupported
}
