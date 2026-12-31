package domain

import (
	"errors"
	"time"
)

var ErrInvalidPhone = errors.New("invalid phone")

type Phone string

func ParsePhone(raw string) (Phone, error) {
	if len(raw) != 11 || raw[0] != '7' {
		return "", ErrInvalidPhone
	}
	for i := 1; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return "", ErrInvalidPhone
		}
	}
	return Phone(raw), nil
}

type Offer struct{ ID, AdvertiserID int64 }

type Check struct {
	Phones                []Phone
	Offers                []Offer
	CreatedAt, DeadlineAt time.Time
}

func (c Check) CanLaunch(now time.Time) bool { return now.Before(c.DeadlineAt) }

func (c Check) LaunchDeadline(expiresAt time.Time) time.Time {
	if !expiresAt.IsZero() && expiresAt.Before(c.DeadlineAt) {
		return expiresAt
	}
	return c.DeadlineAt
}

func (c Check) AdvertiserIDs() []int64 {
	seen := make(map[int64]bool)
	var ids []int64
	for _, o := range c.Offers {
		if !seen[o.AdvertiserID] {
			seen[o.AdvertiserID] = true
			ids = append(ids, o.AdvertiserID)
		}
	}
	return ids
}
