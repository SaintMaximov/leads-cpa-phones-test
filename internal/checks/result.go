package checks

import "github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"

type Status string

const (
	StatusProcessing Status = "processing"
	StatusDone       Status = "done"
)

type Result struct {
	PublicID string
	Status   Status
	Offers   []OfferResult
}

type OfferResult struct {
	Phone   domain.Phone
	OfferID int64
	Status  domain.TaskStatus
}
