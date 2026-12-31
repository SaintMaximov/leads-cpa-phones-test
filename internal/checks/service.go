package checks

import (
	"context"
	"errors"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/transaction"
)

const maxPairs = 10_000

var (
	ErrEmptyCheck   = errors.New("empty check")
	ErrUnknownOffer = errors.New("unknown offer")
	ErrTooLarge     = errors.New("too many check pairs")
	ErrNotFound     = errors.New("check not found")
)

func IsUnavailable(err error) bool {
	return errors.Is(err, transaction.ErrUnavailable)
}

type Store interface {
	FindOffers(ctx context.Context, ids []int64) (map[int64]domain.Offer, error)
	InsertCheck(ctx context.Context, check domain.Check, advertiserIDs []int64) (string, error)
	ReadCheck(ctx context.Context, publicID string) ([]OfferResult, error)
}

type Service struct {
	store       Store
	tx          transaction.Manager
	waitTimeout time.Duration
}

func New(store Store, tx transaction.Manager, waitTimeout time.Duration) *Service {
	return &Service{store: store, tx: tx, waitTimeout: waitTimeout}
}

func (s *Service) Create(ctx context.Context, phones []string, offerIDs []int64) (string, error) {
	if len(phones) == 0 || len(offerIDs) == 0 {
		return "", ErrEmptyCheck
	}

	parsedPhones, err := parseUniquePhones(phones)
	if err != nil {
		return "", err
	}
	ids := uniqueOfferIDs(offerIDs)
	if len(parsedPhones) > maxPairs/len(ids) {
		return "", ErrTooLarge
	}

	var publicID string
	err = s.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		offers, err := s.loadOffers(ctx, ids)
		if err != nil {
			return err
		}
		createdAt := time.Now().UTC().Truncate(time.Microsecond)
		check := domain.Check{
			Phones:     parsedPhones,
			Offers:     offers,
			CreatedAt:  createdAt,
			DeadlineAt: createdAt.Add(s.waitTimeout.Truncate(time.Microsecond)),
		}
		publicID, err = s.store.InsertCheck(ctx, check, check.AdvertiserIDs())
		return err
	})
	if err != nil {
		return "", err
	}
	return publicID, nil
}

func parseUniquePhones(phones []string) ([]domain.Phone, error) {
	seen := make(map[domain.Phone]struct{})
	var parsed []domain.Phone
	for _, raw := range phones {
		phone, err := domain.ParsePhone(raw)
		if err != nil {
			return nil, err
		}
		if _, ok := seen[phone]; ok {
			continue
		}
		seen[phone] = struct{}{}
		parsed = append(parsed, phone)
	}
	return parsed, nil
}

func uniqueOfferIDs(offerIDs []int64) []int64 {
	seen := make(map[int64]struct{})
	var ids []int64
	for _, id := range offerIDs {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids
}

func (s *Service) loadOffers(ctx context.Context, ids []int64) ([]domain.Offer, error) {
	byID, err := s.store.FindOffers(ctx, ids)
	if err != nil {
		return nil, err
	}

	offers := make([]domain.Offer, 0, len(ids))
	for _, id := range ids {
		offer, ok := byID[id]
		if !ok {
			return nil, ErrUnknownOffer
		}
		offers = append(offers, offer)
	}
	return offers, nil
}

func (s *Service) GetResult(ctx context.Context, publicID string) (Result, error) {
	offers, err := s.store.ReadCheck(ctx, publicID)
	if err != nil {
		return Result{}, err
	}
	result := Result{PublicID: publicID, Status: StatusDone, Offers: offers}
	for i := range result.Offers {
		offer := &result.Offers[i]
		if !offer.Status.IsFinal() {
			result.Status = StatusProcessing
		}
		if offer.Status == domain.TaskReserved {
			offer.Status = domain.TaskPending
		}
	}
	return result, nil
}
