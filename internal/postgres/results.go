package postgres

import (
	"context"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
)

func (s *Store) VerifyReserved(ctx context.Context, batch domain.Batch) ([]bool, error) {
	ids := make([]int64, len(batch.Tasks))
	positions := make([]int32, len(batch.Tasks))
	for i, task := range batch.Tasks {
		ids[i], positions[i] = task.CheckID, int32(task.PhonePosition)
	}
	var confirmed []bool
	err := s.DB(ctx).QueryRow(ctx, `SELECT ARRAY(
		SELECT EXISTS (
			SELECT 1 FROM check_tasks t
			WHERE t.advertiser_id = $1 AND t.status = 'reserved'
			  AND (t.check_id, t.phone_position) = (k.check_id, k.phone_position)
		)
		FROM unnest($2::bigint[], $3::integer[]) WITH ORDINALITY AS k(check_id, phone_position, ord)
		ORDER BY k.ord
	)`, batch.AdvertiserID, ids, positions).Scan(&confirmed)
	return confirmed, err
}

func (s *Store) SaveResults(ctx context.Context, batch domain.Batch) error {
	ids, positions, statuses := resultColumns(batch.Tasks)
	_, err := s.DB(ctx).Exec(ctx, `
		UPDATE check_tasks t SET status = u.status
		FROM unnest($2::bigint[], $3::integer[], $4::text[]) AS u(check_id, phone_position, status)
		WHERE t.advertiser_id = $1 AND t.status = 'reserved'
		  AND (t.check_id, t.phone_position) = (u.check_id, u.phone_position)`, batch.AdvertiserID, ids, positions, statuses)
	return err
}

func resultColumns(tasks []domain.Task) ([]int64, []int32, []string) {
	ids := make([]int64, len(tasks))
	positions := make([]int32, len(tasks))
	statuses := make([]string, len(tasks))
	for i, task := range tasks {
		ids[i], positions[i], statuses[i] = task.CheckID, int32(task.PhonePosition), string(task.Status)
	}
	return ids, positions, statuses
}
