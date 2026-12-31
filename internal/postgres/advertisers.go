package postgres

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func (s *Store) LoadQuotas(ctx context.Context, id int64) ([]domain.Quota, error) {
	const query = `SELECT period_seconds, request_limit, remaining, resets_at, exhausted_at
 FROM advertiser_quotas
 WHERE advertiser_id=$1 ORDER BY period_seconds`
	rows, err := s.DB(ctx).Query(ctx, query, id)
	if err != nil {
		return nil, err
	}
	var quotas []domain.Quota
	var period, limit, remaining int
	var reset, exhausted sql.NullTime
	_, err = pgx.ForEachRow(rows, []any{&period, &limit, &remaining, &reset, &exhausted}, func() error {
		q := domain.Quota{
			Limit:       limit,
			Period:      time.Duration(period) * time.Second,
			Remaining:   remaining,
			ResetsAt:    reset.Time,
			ExhaustedAt: exhausted.Time,
		}
		if !q.Valid() {
			return errors.New("invalid advertiser quota")
		}
		quotas = append(quotas, q)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return quotas, nil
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
