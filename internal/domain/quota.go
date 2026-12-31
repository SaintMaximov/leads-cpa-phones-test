package domain

import (
	"errors"
	"time"
)

var ErrInvalidQuota = errors.New("invalid advertiser quota")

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
