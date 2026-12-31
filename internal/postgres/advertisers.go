package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
	"github.com/jackc/pgx/v5/pgtype"
)

// LoadQuotas samples database time after the caller has locked the advertiser.
func (s *Store) LoadQuotas(ctx context.Context, id int64) ([]domain.Quota, time.Time, error) {
	const query = `SELECT statement_timestamp(), q.period_seconds, q.request_limit, q.remaining, q.resets_at, q.exhausted_at
 FROM advertisers a LEFT JOIN advertiser_quotas q ON a.id=q.advertiser_id
 WHERE a.id=$1 ORDER BY q.period_seconds`
	rows, err := s.DB(ctx).Query(ctx, query, id)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer rows.Close()
	var now time.Time
	var quotas []domain.Quota
	for rows.Next() {
		var period, limit, remaining *int
		var reset, exhausted *time.Time
		if err := rows.Scan(&now, &period, &limit, &remaining, &reset, &exhausted); err != nil {
			return nil, time.Time{}, err
		}
		if period == nil {
			continue
		}
		q := domain.Quota{Limit: *limit, Period: time.Duration(*period) * time.Second, Remaining: *remaining}
		if reset != nil {
			q.ResetsAt = *reset
		}
		if exhausted != nil {
			q.ExhaustedAt = *exhausted
		}
		if !q.Valid() {
			return nil, time.Time{}, errors.New("invalid advertiser quota")
		}
		quotas = append(quotas, q)
	}
	if err := rows.Err(); err != nil {
		return nil, time.Time{}, err
	}
	if now.IsZero() {
		return nil, time.Time{}, errors.New("missing advertiser")
	}
	return quotas, now, nil
}

func (s *Store) SaveQuotas(ctx context.Context, a domain.Advertiser) error {
	if len(a.Quotas) == 0 {
		return nil
	}
	periods := make([]int32, len(a.Quotas))
	remaining := make([]int32, len(a.Quotas))
	resets := make([]time.Time, len(a.Quotas))
	exhausted := make([]pgtype.Timestamptz, len(a.Quotas))
	for i, q := range a.Quotas {
		periods[i] = int32(q.Period / time.Second)
		remaining[i] = int32(q.Remaining)
		resets[i] = q.ResetsAt
		exhausted[i] = pgtype.Timestamptz{Time: q.ExhaustedAt, Valid: !q.ExhaustedAt.IsZero()}
	}
	tag, err := s.DB(ctx).Exec(ctx, `UPDATE advertiser_quotas q
 SET remaining=u.remaining, resets_at=u.resets_at, exhausted_at=u.exhausted_at
 FROM unnest($2::integer[],$3::integer[],$4::timestamptz[],$5::timestamptz[]) AS u(period_seconds,remaining,resets_at,exhausted_at)
 WHERE q.advertiser_id=$1 AND q.period_seconds=u.period_seconds`, a.ID, periods, remaining, resets, exhausted)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != int64(len(a.Quotas)) {
		return errors.New("quota set changed during reservation")
	}
	return nil
}
