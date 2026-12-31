-- +goose Up
CREATE INDEX check_tasks_reserved_idx ON check_tasks (check_id, phone_position, advertiser_id)
    WHERE status = 'reserved';

-- +goose Down
DROP INDEX check_tasks_reserved_idx;
