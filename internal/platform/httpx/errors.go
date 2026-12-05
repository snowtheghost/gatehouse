// Package httpx is the shared HTTP plumbing: the error body, JSON decoding with caps,
// the request pipeline that applies the spec's 401, 404, 403, 400, 409 order,
// pagination, and the outer middleware (recovery, logging, input guards).
package httpx

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
)

var statusByCode = map[string]int{
	apperr.Validation: 400, apperr.InvalidLocalTime: 400, apperr.InvalidCard: 400,
	apperr.MaxPerOrderExceeded: 400, apperr.UnsupportedMediaType: 400, apperr.TeamTooDeep: 400, apperr.TeamCycle: 400,
	apperr.Unauthenticated: 401,
	apperr.PaymentDeclined: 402,
	apperr.Forbidden:       403,
	apperr.NotFound:        404,
	apperr.EmailTaken:      409, apperr.SlugTaken: 409, apperr.AlreadyMember: 409, apperr.LastOwner: 409,
	apperr.NoTicketTypes: 409, apperr.EventCancelled: 409, apperr.QuantityBelowSold: 409,
	apperr.SoldOut: 409, apperr.SalesClosed: 409, apperr.IdempotencyConflict: 409,
	apperr.InvalidOrderState: 409, apperr.AlreadyRefunded: 409, apperr.TicketCheckedIn: 409,
	apperr.NotSoldOut: 409, apperr.AlreadyOnWaitlist: 409, apperr.AlreadyCheckedIn: 409, apperr.TicketVoid: 409,
	apperr.TeamNotEmpty:   409,
	apperr.TransferClosed: 409, apperr.TransferLimitReached: 409, // Addendum B, transfers
	apperr.SeatUnavailable: 409, // Addendum B, seats
	apperr.PayloadTooLarge: 413,
	apperr.RateLimited:     429,

	// Addendum B, promo codes (piece B2)
	apperr.InvalidPromoCode: 400,
	apperr.PromoCodeTaken:   409, apperr.PromoCodeExhausted: 409, apperr.PromoCodeAlreadyUsed: 409,
	apperr.MaxRedemptionsBelowUsed: 409,
}

// StatusFor maps a spec error code to its HTTP status (500 for an unknown code).
func StatusFor(code string) int {
	if s, ok := statusByCode[code]; ok {
		return s
	}
	return http.StatusInternalServerError
}

type errorBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// WriteJSON writes v as JSON with the given status.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// WriteErrorCode writes {"error":{"code","message"}} with the status for code.
func WriteErrorCode(w http.ResponseWriter, status int, code, message string) {
	var b errorBody
	b.Error.Code, b.Error.Message = code, message
	WriteJSON(w, status, b)
}

// WriteError writes err as the spec's error body. An *apperr.Error keeps its code;
// anything else is logged (message only, never request data) and becomes 500 internal_error.
func WriteError(w http.ResponseWriter, r *http.Request, err error) {
	var ae *apperr.Error
	if errors.As(err, &ae) {
		WriteErrorCode(w, StatusFor(ae.Code), ae.Code, ae.Message)
		return
	}
	slog.Error("internal error", "method", r.Method, "path", r.URL.Path, "err", err.Error())
	WriteErrorCode(w, http.StatusInternalServerError, "internal_error", "internal server error")
}
