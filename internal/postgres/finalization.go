package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
	"github.com/jackc/pgx/v5"
)

func (s *Store) FindQuotaFinalizationAdvertisers(ctx context.Context) ([]int64, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	rows, err := s.DB(ctx).Query(ctx, `
		SELECT DISTINCT q.advertiser_id
		FROM advertiser_quotas q
		WHERE q.remaining = 0 AND q.resets_at > $1
		  AND EXISTS (
			SELECT 1 FROM check_tasks t
			WHERE t.advertiser_id = q.advertiser_id AND t.status = 'pending'
		  )
		ORDER BY q.advertiser_id`, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

func (s *Store) FindDeadlineFinalizationAdvertisers(ctx context.Context) ([]int64, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	rows, err := s.DB(ctx).Query(ctx, `SELECT DISTINCT pending.advertiser_id
		FROM (
			SELECT DISTINCT advertiser_id, check_id FROM check_tasks WHERE status = 'pending'
		) pending
		JOIN checks c ON c.id = pending.check_id
		WHERE c.deadline_at <= $1
		ORDER BY pending.advertiser_id`, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

func (s *Store) LockFinalizationAdvertiser(ctx context.Context, id int64) (bool, error) {
	err := s.DB(ctx).QueryRow(ctx, `SELECT id FROM advertisers WHERE id=$1 FOR NO KEY UPDATE SKIP LOCKED`, id).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s *Store) LockPendingFinalizationTasks(ctx context.Context, id int64, through time.Time, limit int) ([]domain.Task, error) {
	rows, err := s.DB(ctx).Query(ctx, `
		SELECT t.check_id, t.phone_position, c.deadline_at
		FROM check_tasks t JOIN checks c ON c.id = t.check_id
		WHERE t.advertiser_id = $1 AND t.status = 'pending' AND c.deadline_at <= $2
		ORDER BY t.phone_position, t.check_id
		LIMIT $3 FOR UPDATE OF t SKIP LOCKED`, id, through, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Task, error) {
		var task domain.Task
		err := row.Scan(&task.CheckID, &task.PhonePosition, &task.LaunchDeadlineAt)
		return task, err
	})
}

func (s *Store) UpdatePendingFinalizationTasks(ctx context.Context, id int64, tasks []domain.Task) (int64, error) {
	checkIDs, positions, statuses := resultColumns(tasks)
	tag, err := s.DB(ctx).Exec(ctx, `
		UPDATE check_tasks t SET status = u.status
		FROM unnest($2::bigint[], $3::integer[], $4::text[]) AS u(check_id, phone_position, status)
		WHERE t.advertiser_id = $1 AND t.status = 'pending'
		  AND (t.check_id, t.phone_position) = (u.check_id, u.phone_position)`, id, checkIDs, positions, statuses)
	return tag.RowsAffected(), err
}

func (s *Store) FinalizeExpiredReservations(ctx context.Context, delay time.Duration, limit int) (int64, error) {
	tag, err := s.DB(ctx).Exec(ctx, `
		UPDATE check_tasks t SET status = 'error'
		FROM (
			SELECT r.check_id, r.phone_position, r.advertiser_id
			FROM check_tasks r JOIN checks c ON c.id = r.check_id
			WHERE r.status = 'reserved' AND c.deadline_at <= $1
			ORDER BY r.check_id, r.phone_position, r.advertiser_id
			LIMIT $2 FOR UPDATE OF r SKIP LOCKED
		) expired
		WHERE t.status = 'reserved'
		  AND (t.check_id, t.phone_position, t.advertiser_id) =
		      (expired.check_id, expired.phone_position, expired.advertiser_id)`, time.Now().UTC().Add(-delay), limit)
	return tag.RowsAffected(), err
}
