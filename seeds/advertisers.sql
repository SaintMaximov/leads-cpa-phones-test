BEGIN;

-- Repeat the ten batch profiles across the three groups of advertisers.
INSERT INTO advertisers (id, max_batch_size)
SELECT profile + id_offset, max_batch_size
FROM (VALUES
    (1, 1),
    (2, 1000),
    (3, 100),
    (4, 10),
    (5, NULL),
    (6, 1000),
    (7, 1),
    (8, 50),
    (9, NULL),
    (10, NULL)
) AS profiles (profile, max_batch_size)
CROSS JOIN generate_series(0, 20, 10) AS offsets (id_offset)
ON CONFLICT (id) DO NOTHING;

-- The three groups have three, two, and one offers per advertiser.
INSERT INTO offers (id, advertiser_id)
SELECT 100 * advertiser_id + offer_number, advertiser_id
FROM generate_series(1, 30) AS advertisers (advertiser_id)
CROSS JOIN LATERAL generate_series(1, 3 - (advertiser_id - 1) / 10) AS offers (offer_number)
ON CONFLICT (id) DO NOTHING;

INSERT INTO advertiser_quotas (advertiser_id, period_seconds, request_limit, remaining)
SELECT profile + id_offset, period_seconds, request_limit, request_limit
FROM (VALUES
    (1,     1,    1),
    (2,     1,   10),
    (2,  3600, 1000),
    (3,    60,   60),
    (4,     1,    5),
    (5,  3600,  100),
    (6, 86400,  500),
    (8,     1,    2),
    (8,    60,   30),
    (8,  3600,  500),
    (8, 86400, 3000),
    (9, 86400,    1)
) AS profiles (profile, period_seconds, request_limit)
CROSS JOIN generate_series(0, 20, 10) AS offsets (id_offset)
ON CONFLICT (advertiser_id, period_seconds) DO NOTHING;

COMMIT;
