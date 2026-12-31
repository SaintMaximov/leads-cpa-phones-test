package postgres

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/checks"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/transaction"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/puddle/v2"
)

func (s *Store) FindOffers(ctx context.Context, ids []int64) (map[int64]domain.Offer, error) {
	rows, err := s.DB(ctx).Query(ctx, `SELECT id, advertiser_id FROM offers WHERE id = ANY($1::bigint[])`, ids)
	if err != nil {
		return nil, fmt.Errorf("query offers: %w", dbError(err))
	}
	defer rows.Close()
	byID := make(map[int64]domain.Offer, len(ids))
	for rows.Next() {
		var offer domain.Offer
		if err := rows.Scan(&offer.ID, &offer.AdvertiserID); err != nil {
			return nil, fmt.Errorf("scan offer: %w", err)
		}
		byID[offer.ID] = offer
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read offers: %w", dbError(err))
	}
	return byID, nil
}

func (s *Store) InsertCheck(ctx context.Context, check domain.Check, advertiserIDs []int64, waitTimeout time.Duration) (string, error) {
	db := s.DB(ctx)
	var checkID int64
	var publicID string
	err := db.QueryRow(ctx, `
		INSERT INTO checks (public_id, created_at, deadline_at)
		VALUES (gen_random_uuid(), statement_timestamp(), statement_timestamp() + $1::bigint * interval '1 microsecond')
		RETURNING id, public_id::text`, waitTimeout.Microseconds()).Scan(&checkID, &publicID)
	if err != nil {
		return "", fmt.Errorf("insert check: %w", dbError(err))
	}
	if _, err := db.Exec(ctx, `
		INSERT INTO check_phones (check_id, position, phone)
		SELECT $1, position, phone
		FROM unnest($2::text[]) WITH ORDINALITY AS input(phone, position)`, checkID, check.Phones); err != nil {
		return "", fmt.Errorf("insert check phones: %w", dbError(err))
	}
	offerIDs := make([]int64, len(check.Offers))
	offerAdvertisers := make([]int64, len(check.Offers))
	for i, offer := range check.Offers {
		offerIDs[i], offerAdvertisers[i] = offer.ID, offer.AdvertiserID
	}
	if _, err := db.Exec(ctx, `
		INSERT INTO check_offers (check_id, offer_id, advertiser_id, position)
		SELECT $1, offer_id, advertiser_id, position
		FROM unnest($2::bigint[], $3::bigint[]) WITH ORDINALITY AS input(offer_id, advertiser_id, position)`,
		checkID, offerIDs, offerAdvertisers); err != nil {
		return "", fmt.Errorf("insert check offers: %w", dbError(err))
	}
	if _, err := db.Exec(ctx, `
		INSERT INTO check_tasks (check_id, phone_position, advertiser_id)
		SELECT $1, phone_position, advertiser_id
		FROM generate_series(1, $2::integer) AS phones(phone_position)
		CROSS JOIN unnest($3::bigint[]) AS advertisers(advertiser_id)`, checkID, len(check.Phones), advertiserIDs); err != nil {
		return "", fmt.Errorf("insert check tasks: %w", dbError(err))
	}
	return publicID, nil
}

func (s *Store) ReadCheck(ctx context.Context, publicID string) ([]checks.OfferResult, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	rows, err := s.DB(ctx).Query(ctx, `
		SELECT p.phone, o.offer_id, t.status
		FROM checks c
		JOIN check_phones p ON p.check_id = c.id
		JOIN check_offers o ON o.check_id = c.id
		JOIN check_tasks t ON (t.check_id, t.phone_position, t.advertiser_id) = (c.id, p.position, o.advertiser_id)
		WHERE c.public_id = $1
		ORDER BY p.position, o.position`, publicID)
	if err != nil {
		return nil, fmt.Errorf("query check: %w", dbError(err))
	}
	defer rows.Close()
	var offers []checks.OfferResult
	for rows.Next() {
		var result checks.OfferResult
		if err := rows.Scan(&result.Phone, &result.OfferID, &result.Status); err != nil {
			return nil, fmt.Errorf("scan result: %w", err)
		}
		offers = append(offers, result)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read check: %w", dbError(err))
	}
	if len(offers) == 0 {
		return nil, checks.ErrNotFound
	}
	return offers, nil
}

func dbError(err error) error {
	if _, ok := errors.AsType[*pgconn.ConnectError](err); ok {
		return fmt.Errorf("%w: %w", transaction.ErrUnavailable, err)
	}
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok {
		switch pgErr.Code {
		case "25P04", "53300", "57P01", "57P02", "57P03":
			return fmt.Errorf("%w: %w", transaction.ErrUnavailable, err)
		}
		if strings.HasPrefix(pgErr.Code, "08") {
			return fmt.Errorf("%w: %w", transaction.ErrUnavailable, err)
		}
		return err
	}
	if _, ok := errors.AsType[*net.OpError](err); ok ||
		pgconn.Timeout(err) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, pgconn.ErrConnClosed) || errors.Is(err, puddle.ErrClosedPool) {
		return fmt.Errorf("%w: %w", transaction.ErrUnavailable, err)
	}
	return err
}
