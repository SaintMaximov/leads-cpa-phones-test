package api

import (
	"errors"
	"net/http"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/checks"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
)

type errorResponse struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

var invalidJSON = errorResponse{"invalid_json", "The request body must be valid JSON with phone strings and integer offer IDs."}
var unavailable = errorResponse{"service_unavailable", "The service is temporarily unavailable."}

func serviceError(err error) (int, errorResponse) {
	switch {
	case errors.Is(err, domain.ErrInvalidPhone):
		return http.StatusBadRequest, errorResponse{"invalid_phone", "Each phone must contain 11 digits and start with 7."}
	case errors.Is(err, checks.ErrEmptyCheck):
		return http.StatusBadRequest, errorResponse{"empty_check", "Both phones and offers must be nonempty arrays."}
	case errors.Is(err, checks.ErrTooLarge):
		return http.StatusBadRequest, errorResponse{"check_too_large", "The check exceeds 10,000 unique phone and offer pairs."}
	case errors.Is(err, checks.ErrUnknownOffer):
		return http.StatusBadRequest, errorResponse{"unknown_offer", "At least one offer does not exist."}
	case errors.Is(err, checks.ErrNotFound):
		return http.StatusNotFound, errorResponse{"check_not_found", "The check does not exist."}
	case checks.IsUnavailable(err):
		return http.StatusServiceUnavailable, unavailable
	default:
		return http.StatusInternalServerError, errorResponse{"internal_error", "The request could not be completed."}
	}
}
