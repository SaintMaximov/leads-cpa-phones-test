package transaction

import (
	"context"
	"errors"
)

var ErrUnavailable = errors.New("database unavailable")

// Manager runs a callback with a transaction bound to the supplied context.
type Manager interface {
	WithinTransaction(ctx context.Context, fn func(context.Context) error) error
}
