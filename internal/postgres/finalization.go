package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func (s *Store) FindQuotaFinalizationAdvertisers(ctx context.Context) ([]int64, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	rows, err := s.DB(ctx).Query(ctx, `SELECT a.id FROM advertisers a
		WHERE EXISTS (
			SELECT 1 FROM advertiser_quotas q
			WHERE q.advertiser_id=a.id AND q.remaining=0 AND q.resets_at>statement_timestamp()
		) AND EXISTS (
			SELECT 1 FROM check_tasks t WHERE t.advertiser_id=a.id AND t.status='pending'
		)
		ORDER BY a.id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

func (s *Store) FindDeadlineFinalizationAdvertisers(ctx context.Context) ([]int64, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	rows, err := s.DB(ctx).Query(ctx, `SELECT a.id FROM advertisers a
		WHERE EXISTS (
			SELECT 1 FROM check_tasks t JOIN checks c ON c.id=t.check_id
			WHERE t.advertiser_id=a.id AND t.status='pending' AND c.deadline_at<=statement_timestamp()
		)
		ORDER BY a.id`)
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

func (s *Store) LockPendingFinalizationTasks(ctx context.Context, id int64, now, through time.Time, limit int) ([]domain.Task, error) {
	// Exclude gaps before the limit so unchanged future tasks cannot hide actionable work.
	rows, err := s.DB(ctx).Query(ctx, `SELECT t.check_id, t.phone_position, c.deadline_at
		FROM check_tasks t JOIN checks c ON c.id=t.check_id
		WHERE t.advertiser_id=$1 AND t.status='pending' AND c.deadline_at<=$3
			AND (c.deadline_at<=$2 OR EXISTS (
				SELECT 1 FROM advertiser_quotas q
				WHERE q.advertiser_id=t.advertiser_id AND q.remaining=0
					AND q.exhausted_at<c.deadline_at AND c.deadline_at<=q.resets_at
			))
		ORDER BY t.check_id, t.phone_position LIMIT $4 FOR UPDATE OF t SKIP LOCKED`, id, now, through, limit)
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
	checkIDs := make([]int64, len(tasks))
	positions := make([]int32, len(tasks))
	statuses := make([]string, len(tasks))
	for i, task := range tasks {
		checkIDs[i] = task.CheckID
		positions[i] = int32(task.PhonePosition)
		statuses[i] = string(task.Status)
	}
	tag, err := s.DB(ctx).Exec(ctx, `UPDATE check_tasks t SET status=target.status
		FROM unnest($2::bigint[], $3::integer[], $4::text[]) AS target(check_id, phone_position, status)
		WHERE t.advertiser_id=$1 AND t.check_id=target.check_id AND t.phone_position=target.phone_position
			AND t.status='pending'`, id, checkIDs, positions, statuses)
	return tag.RowsAffected(), err
}

func (s *Store) FinalizeExpiredReservations(ctx context.Context, delay time.Duration, limit int) (int64, error) {
	tag, err := s.DB(ctx).Exec(ctx, `WITH expired AS MATERIALIZED (
		SELECT t.check_id, t.phone_position, t.advertiser_id
		FROM check_tasks t JOIN checks c ON c.id=t.check_id
		WHERE t.status='reserved' AND c.deadline_at<=statement_timestamp()-$1::interval
		ORDER BY t.check_id, t.phone_position, t.advertiser_id LIMIT $2 FOR UPDATE OF t SKIP LOCKED
	)
	UPDATE check_tasks t SET status='error' FROM expired e
	WHERE t.check_id=e.check_id AND t.phone_position=e.phone_position AND t.advertiser_id=e.advertiser_id
		AND t.status='reserved'`, pgtype.Interval{Microseconds: delay.Microseconds(), Valid: true}, limit)
	return tag.RowsAffected(), err
}
