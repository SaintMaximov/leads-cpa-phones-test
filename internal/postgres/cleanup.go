package postgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

func (s *Store) LockExpiredChecks(
	ctx context.Context,
	retention time.Duration,
	limit int,
) ([]int64, error) {
	rows, err := s.DB(ctx).Query(ctx, `
		SELECT c.id FROM checks c
		WHERE c.created_at <= $1
		  AND NOT EXISTS (
			SELECT 1 FROM check_tasks t
			WHERE t.check_id = c.id AND t.status IN ('pending', 'reserved')
		  )
		ORDER BY c.created_at, c.id
		LIMIT $2 FOR UPDATE OF c SKIP LOCKED`, time.Now().UTC().Add(-retention), limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

func (s *Store) DeleteExpiredChecks(ctx context.Context, ids []int64) (int64, error) {
	tag, err := s.DB(ctx).Exec(ctx, `DELETE FROM checks WHERE id=ANY($1::bigint[])`, ids)
	return tag.RowsAffected(), err
}
