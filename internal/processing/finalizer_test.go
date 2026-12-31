package processing

import (
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFinalizerStopDuringQuotaProbe(t *testing.T) {
	execute := t.Context()
	admission, stop := context.WithCancel(execute)
	defer stop()
	store := stoppingQuotaProbe{t: t, stop: stop}
	finalizer := NewFinalizer(store, nil, 0, slog.New(slog.DiscardHandler))

	_, err := finalizer.RunOnce(admission, execute)

	require.ErrorIs(t, err, context.Canceled)
}

type stoppingQuotaProbe struct {
	FinalizationStore
	t    *testing.T
	stop context.CancelFunc
}

func (s stoppingQuotaProbe) FindQuotaFinalizationAdvertisers(ctx context.Context) ([]int64, error) {
	s.stop()
	require.NoError(s.t, ctx.Err(), "admitted probe must be allowed to finish")
	return []int64{1}, nil
}

func (s stoppingQuotaProbe) FindDeadlineFinalizationAdvertisers(context.Context) ([]int64, error) {
	s.t.Fatal("deadline probe started after admission stopped")
	return nil, nil
}
