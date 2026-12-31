package api

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/checks"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
	"github.com/google/uuid"
)

const maxBodyBytes = 256 * 1024

type createRequest struct {
	Phones []string `json:"phones"`
	Offers []int64  `json:"offers"`
}

// JSON normally decodes null array elements as zero values. These lists
// require actual strings and integers without allocating a pointer per item.
var createRequestOptions = json.WithUnmarshalers(json.JoinUnmarshalers(
	json.UnmarshalFromFunc(rejectNull[string]),
	json.UnmarshalFromFunc(rejectNull[int64]),
))

func rejectNull[T any](dec *jsontext.Decoder, _ *T) error {
	if dec.PeekKind() == jsontext.KindNull {
		return errors.New("null list element")
	}
	return errors.ErrUnsupported
}

type createResponse struct {
	ID string `json:"id"`
}

type checkResponse struct {
	ID      string          `json:"id"`
	Status  checks.Status   `json:"status"`
	Results []offerResponse `json:"results"`
}

type offerResponse struct {
	Phone  domain.Phone      `json:"phone"`
	Offer  int64             `json:"offer"`
	Status domain.TaskStatus `json:"status"`
}

func (h handler) createCheck(w http.ResponseWriter, r *http.Request) (int, any) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
			return http.StatusRequestEntityTooLarge, errorResponse{"request_too_large", "The request body exceeds 256 KiB."}
		}
		return http.StatusBadRequest, invalidJSON
	}

	var input *createRequest
	if err := json.Unmarshal(body, &input, createRequestOptions); err != nil || input == nil {
		return http.StatusBadRequest, invalidJSON
	}
	id, err := h.service.Create(r.Context(), input.Phones, input.Offers)
	if err != nil {
		return serviceError(err)
	}
	return http.StatusAccepted, createResponse{ID: id}
}

func (h handler) getCheck(_ http.ResponseWriter, r *http.Request) (int, any) {
	id := r.PathValue("id")
	parsed, err := uuid.Parse(id)
	if len(id) != 36 || err != nil {
		return http.StatusBadRequest, errorResponse{"invalid_check_id", "The check ID must be a UUID."}
	}
	result, err := h.service.GetResult(r.Context(), parsed.String())
	if err != nil {
		return serviceError(err)
	}
	response := checkResponse{ID: result.PublicID, Status: result.Status, Results: make([]offerResponse, len(result.Offers))}
	for i, offer := range result.Offers {
		response.Results[i] = offerResponse{Phone: offer.Phone, Offer: offer.OfferID, Status: offer.Status}
	}
	return http.StatusOK, response
}
