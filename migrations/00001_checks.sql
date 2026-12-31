-- +goose Up
CREATE TABLE advertisers (
    id bigint PRIMARY KEY,
    max_batch_size integer
);

CREATE TABLE advertiser_quotas (
    advertiser_id bigint NOT NULL REFERENCES advertisers (id),
    period_seconds integer NOT NULL,
    request_limit integer NOT NULL,
    remaining integer NOT NULL,
    resets_at timestamptz,
    exhausted_at timestamptz,
    PRIMARY KEY (advertiser_id, period_seconds)
);

CREATE TABLE offers (
    id bigint PRIMARY KEY,
    advertiser_id bigint NOT NULL REFERENCES advertisers (id)
);

CREATE TABLE checks (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    public_id uuid NOT NULL UNIQUE,
    created_at timestamptz NOT NULL,
    deadline_at timestamptz NOT NULL
);

CREATE TABLE check_phones (
    check_id bigint NOT NULL REFERENCES checks (id) ON DELETE CASCADE,
    position integer NOT NULL,
    phone text NOT NULL,
    PRIMARY KEY (check_id, position),
    UNIQUE (check_id, phone)
);

CREATE TABLE check_offers (
    check_id bigint NOT NULL REFERENCES checks (id) ON DELETE CASCADE,
    offer_id bigint NOT NULL REFERENCES offers (id),
    advertiser_id bigint NOT NULL REFERENCES advertisers (id),
    position integer NOT NULL,
    PRIMARY KEY (check_id, offer_id),
    UNIQUE (check_id, position)
);

CREATE TABLE check_tasks (
    check_id bigint NOT NULL,
    phone_position integer NOT NULL,
    advertiser_id bigint NOT NULL REFERENCES advertisers (id),
    status text NOT NULL DEFAULT 'pending',
    PRIMARY KEY (check_id, phone_position, advertiser_id),
    FOREIGN KEY (check_id, phone_position) REFERENCES check_phones (check_id, position) ON DELETE CASCADE
);

CREATE INDEX check_tasks_pending_idx ON check_tasks (advertiser_id, phone_position, check_id)
    WHERE status = 'pending';
CREATE INDEX checks_created_at_idx ON checks (created_at);

-- +goose Down
DROP TABLE check_tasks;
DROP TABLE check_offers;
DROP TABLE check_phones;
DROP TABLE checks;
DROP TABLE offers;
DROP TABLE advertiser_quotas;
DROP TABLE advertisers;
