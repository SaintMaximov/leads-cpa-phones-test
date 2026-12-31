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
	InsertCheck(ctx context.Context, check domain.Check, advertiserIDs []int64, waitTimeout time.Duration) (string, error)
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

	check := domain.Check{}
	seenPhones := make(map[domain.Phone]struct{})
	for _, raw := range phones {
		phone, err := domain.ParsePhone(raw)
		if err != nil {
			return "", err
		}
		if _, ok := seenPhones[phone]; !ok {
			seenPhones[phone] = struct{}{}
			check.Phones = append(check.Phones, phone)
		}
	}
	seenOffers := make(map[int64]struct{})
	var ids []int64
	for _, id := range offerIDs {
		if _, ok := seenOffers[id]; !ok {
			seenOffers[id] = struct{}{}
			ids = append(ids, id)
		}
	}
	if len(check.Phones) > maxPairs/len(ids) {
		return "", ErrTooLarge
	}

	var publicID string
	if err := s.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		offers, err := s.store.FindOffers(ctx, ids)
		if err != nil {
			return err
		}
		check.Offers = make([]domain.Offer, 0, len(ids))
		for _, id := range ids {
			offer, ok := offers[id]
			if !ok {
				return ErrUnknownOffer
			}
			check.Offers = append(check.Offers, offer)
		}
		publicID, err = s.store.InsertCheck(ctx, check, check.AdvertiserIDs(), s.waitTimeout)
		return err
	}); err != nil {
		return "", err
	}
	return publicID, nil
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
