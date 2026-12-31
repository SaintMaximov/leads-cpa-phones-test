package domain

import "time"

type Quota struct {
	Limit                 int
	Period                time.Duration
	Remaining             int
	ResetsAt, ExhaustedAt time.Time
}

func (q Quota) Valid() bool {
	if q.Period <= 0 || q.Limit <= 0 {
		return false
	}
	if q.Remaining < 0 || q.Remaining > q.Limit {
		return false
	}
	if q.ResetsAt.IsZero() {
		return q.Remaining == q.Limit && q.ExhaustedAt.IsZero()
	}
	if q.Remaining == 0 {
		return !q.ExhaustedAt.IsZero() && q.ExhaustedAt.Before(q.ResetsAt)
	}
	return q.Remaining < q.Limit && q.ExhaustedAt.IsZero()
}

func (q Quota) Available(now time.Time) bool { return q.Remaining > 0 || !now.Before(q.ResetsAt) }

func (q *Quota) consume(now time.Time) {
	if !now.Before(q.ResetsAt) {
		q.Remaining = q.Limit
		q.ResetsAt = now.Add(q.Period)
		q.ExhaustedAt = time.Time{}
	}
	q.Remaining--
	if q.Remaining == 0 {
		q.ExhaustedAt = now
	}
}

func (q Quota) Blocks(deadline time.Time) bool {
	if q.ExhaustedAt.IsZero() {
		return false
	}
	return q.ExhaustedAt.Before(deadline) && !deadline.After(q.ResetsAt)
}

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
