package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
	"github.com/jackc/pgx/v5"
)

func (s *Store) LockDispatchCandidate(
	ctx context.Context,
	after int64,
	excluded []int64,
) (domain.Advertiser, bool, error) {
	// Stop at the first launchable task instead of joining the entire pending queue.
	const query = `
		SELECT a.id, COALESCE(a.max_batch_size, 0)
		FROM advertisers a
		WHERE NOT (a.id = ANY(COALESCE($2::bigint[], '{}')))
		  AND NOT EXISTS (
			SELECT 1 FROM advertiser_quotas q
			WHERE q.advertiser_id = a.id AND q.remaining = 0 AND q.resets_at > $3
		  )
		  AND (
			SELECT true FROM check_tasks t
			JOIN checks c ON c.id = t.check_id
			WHERE t.advertiser_id = a.id AND t.status = 'pending' AND c.deadline_at > $3
			LIMIT 1
		  )
		ORDER BY (a.id <= $1), a.id
		LIMIT 1 FOR NO KEY UPDATE OF a SKIP LOCKED`
	var advertiser domain.Advertiser
	err := s.DB(ctx).QueryRow(ctx, query, after, excluded, time.Now().UTC()).Scan(&advertiser.ID, &advertiser.MaxBatchSize)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Advertiser{}, false, nil
	}
	return advertiser, err == nil, err
}

func (s *Store) PendingTasks(
	ctx context.Context,
	advertiserID int64,
	limit int,
) ([]domain.Task, error) {
	const query = `
		SELECT t.check_id, t.phone_position, c.deadline_at, p.phone
		FROM check_tasks t
		JOIN checks c ON c.id = t.check_id
		JOIN check_phones p ON (p.check_id, p.position) = (t.check_id, t.phone_position)
		WHERE t.advertiser_id = $1 AND t.status = 'pending' AND c.deadline_at > $2
		ORDER BY t.phone_position, t.check_id
		LIMIT $3`
	rows, err := s.DB(ctx).Query(ctx, query, advertiserID, time.Now().UTC(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tasks []domain.Task
	for rows.Next() {
		task := domain.Task{Status: domain.TaskPending}
		var raw string
		if err := rows.Scan(&task.CheckID, &task.PhonePosition, &task.LaunchDeadlineAt, &raw); err != nil {
			return nil, err
		}
		task.Phone, err = domain.ParsePhone(raw)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, task)
	}
	return tasks, rows.Err()
}

func (s *Store) SaveReservations(ctx context.Context, batch domain.Batch) error {
	const query = `
		UPDATE check_tasks t SET status = 'reserved'
		FROM unnest($2::bigint[], $3::integer[]) AS u(check_id, phone_position)
		WHERE t.advertiser_id = $1 AND t.status = 'pending'
		  AND (t.check_id, t.phone_position) = (u.check_id, u.phone_position)`
	ids := make([]int64, len(batch.Tasks))
	positions := make([]int32, len(batch.Tasks))
	for i, task := range batch.Tasks {
		ids[i] = task.CheckID
		positions[i] = int32(task.PhonePosition)
	}
	tag, err := s.DB(ctx).Exec(ctx, query, batch.AdvertiserID, ids, positions)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != int64(len(batch.Tasks)) {
		return errors.New("selected tasks changed during reservation")
	}
	return nil
}
