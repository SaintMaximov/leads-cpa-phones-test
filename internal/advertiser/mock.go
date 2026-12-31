package advertiser

import (
	"context"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
)

// Client simulates advertiser membership using immutable profiles loaded at startup.
type Client struct {
	fallback    profile
	advertisers map[int64]profile
}

func (c *Client) Check(
	ctx context.Context,
	advertiserID int64,
	phones []domain.Phone,
) (map[domain.Phone]domain.Membership, error) {
	p, ok := c.advertisers[advertiserID]
	if !ok {
		p = c.fallback
	}
	if p.delay > 0 {
		timer := time.NewTimer(p.delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.err != nil {
		return nil, p.err
	}
	results := make(map[domain.Phone]domain.Membership, len(phones))
	for _, phone := range phones {
		digit := phone[len(phone)-1] - '0'
		recordMembership(results, phone, p.suffixes[digit])
	}
	return results, nil
}

func recordMembership(
	results map[domain.Phone]domain.Membership,
	phone domain.Phone,
	membership domain.Membership,
) {
	if previous, exists := results[phone]; exists && previous != membership {
		membership = domain.MembershipUnknown
	}
	results[phone] = membership
}
