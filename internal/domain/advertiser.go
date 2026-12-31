package domain

import "time"

type Advertiser struct {
	ID           int64
	MaxBatchSize int
	Quotas       []Quota
}

func (a Advertiser) BatchSize() int {
	const maxTasks = 10000
	if a.MaxBatchSize == 0 {
		return maxTasks
	}
	return min(a.MaxBatchSize, maxTasks)
}

func (a Advertiser) Blocks(deadline time.Time) bool {
	for _, q := range a.Quotas {
		if q.Blocks(deadline) {
			return true
		}
	}
	return false
}

// TryReserve consumes one request in all windows or none. Zero expiry means unlimited.
func (a *Advertiser) TryReserve(now time.Time) (expiresAt time.Time, ok bool) {
	for _, q := range a.Quotas {
		if !q.Available(now) {
			return time.Time{}, false
		}
	}
	for i := range a.Quotas {
		q := &a.Quotas[i]
		q.consume(now)
		if expiresAt.IsZero() || q.ResetsAt.Before(expiresAt) {
			expiresAt = q.ResetsAt
		}
	}
	return expiresAt, true
}

// PendingFinalizationStatus uses only the evidence in the currently stored quota windows.
func (a Advertiser) PendingFinalizationStatus(deadline, now time.Time) TaskStatus {
	if a.Blocks(deadline) {
		return TaskLimit
	}
	if !now.Before(deadline) {
		return TaskError
	}
	return TaskPending
}
