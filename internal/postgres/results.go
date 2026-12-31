package postgres

import (
	"context"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
)

func (s *Store) VerifyReserved(ctx context.Context, batch domain.Batch) ([]bool, time.Time, error) {
	ids := make([]int64, len(batch.Tasks))
	positions := make([]int32, len(batch.Tasks))
	for i, task := range batch.Tasks {
		ids[i], positions[i] = task.CheckID, int32(task.PhonePosition)
	}
	var confirmed []bool
	var now time.Time
	// A left join can repeatedly scan every live reservation when the
	// planner underestimates the size of a newly reserved batch.
	err := s.DB(ctx).QueryRow(ctx, `SELECT statement_timestamp(), ARRAY(
		SELECT COALESCE((
			SELECT true FROM check_tasks t
			WHERE t.check_id = k.check_id AND t.phone_position = k.phone_position
			  AND t.advertiser_id = $1 AND t.status = 'reserved'
		), false)
		FROM unnest($2::bigint[], $3::integer[]) WITH ORDINALITY AS k(check_id, phone_position, ord)
		ORDER BY k.ord
	)`, batch.AdvertiserID, ids, positions).Scan(&now, &confirmed)
	return confirmed, now, err
}

func (s *Store) SaveResults(ctx context.Context, batch domain.Batch) error {
	ids, positions, statuses := resultColumns(batch.Tasks)
	_, err := s.DB(ctx).Exec(ctx, `UPDATE check_tasks t SET status = u.status
 FROM unnest($2::bigint[], $3::integer[], $4::text[]) AS u(check_id, phone_position, status)
 WHERE t.check_id = u.check_id AND t.phone_position = u.phone_position
   AND t.advertiser_id = $1 AND t.status = 'reserved'`, batch.AdvertiserID, ids, positions, statuses)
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
