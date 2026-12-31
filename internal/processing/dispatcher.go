package processing

import (
	"context"
	"log/slog"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
)

const idleInterval = 100 * time.Millisecond

type ReserveFunc func(ctx context.Context, after int64, excluded []int64) (*domain.Batch, error)
type ProcessFunc func(context.Context, domain.Batch) error

type Dispatcher struct {
	reserve       ReserveFunc
	process       ProcessFunc
	maxWorkers    int
	perAdvertiser int
	log           *slog.Logger
}

func NewDispatcher(
	reserve ReserveFunc,
	process ProcessFunc,
	maxWorkers, perAdvertiser int,
	log *slog.Logger,
) *Dispatcher {
	return &Dispatcher{reserve: reserve, process: process, maxWorkers: maxWorkers, perAdvertiser: perAdvertiser, log: log}
}

// Run stops admitting work on stop but waits for every started worker to return,
// even when execute is canceled. An in-flight reservation belongs to execute.
func (d *Dispatcher) Run(stop, execute context.Context) {
	completed := make(chan int64, d.maxWorkers)
	counts := make(map[int64]int)
	active := 0
	var cursor int64
	var excluded []int64
	release := func(id int64) {
		active--
		counts[id]--
		if counts[id] == 0 {
			delete(counts, id)
		}
	}
	for stop.Err() == nil && execute.Err() == nil {
		for len(completed) > 0 {
			release(<-completed)
		}
		if active == d.maxWorkers {
			select {
			case id := <-completed:
				release(id)
			case <-stop.Done():
			case <-execute.Done():
			}
			continue
		}
		excluded = d.excludedAdvertisers(excluded, counts)
		if stop.Err() != nil {
			break
		}
		batch := d.pollBatch(stop, execute, cursor, excluded)
		if batch == nil {
			continue
		}
		cursor = batch.AdvertiserID
		counts[cursor]++
		active++
		go d.runBatch(execute, batch, completed)
	}
	for range active {
		<-completed
	}
}

func (d *Dispatcher) excludedAdvertisers(excluded []int64, counts map[int64]int) []int64 {
	excluded = excluded[:0]
	for id, count := range counts {
		if count >= d.perAdvertiser {
			excluded = append(excluded, id)
		}
	}
	return excluded
}

func (d *Dispatcher) pollBatch(
	stop, execute context.Context,
	cursor int64,
	excluded []int64,
) *domain.Batch {
	batch, err := d.reserve(execute, cursor, excluded)
	if err == nil && batch != nil {
		return batch
	}
	if err != nil && execute.Err() == nil {
		d.log.Error("reservation failed")
	}
	select {
	case <-time.After(idleInterval):
	case <-stop.Done():
	case <-execute.Done():
	}
	return nil
}

func (d *Dispatcher) runBatch(
	execute context.Context,
	batch *domain.Batch,
	completed chan<- int64,
) {
	defer func() { completed <- batch.AdvertiserID }()
	if err := d.process(execute, *batch); err != nil && execute.Err() == nil {
		d.log.Error("batch processing failed", "advertiser_id", batch.AdvertiserID, "batch_size", len(batch.Tasks))
	}
}
