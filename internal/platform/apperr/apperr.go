// Package apperr is the one error type every service returns for an expected failure.
// Code is always one of the spec's error codes; the HTTP layer maps it to a status
// (see httpx.StatusFor). Services never import net/http.
package apperr

import "fmt"

// The spec's error codes, grouped by the status they map to.
const (
	// 400
	Validation           = "validation_error"
	InvalidLocalTime     = "invalid_local_time"
	InvalidCard          = "invalid_card"
	MaxPerOrderExceeded  = "max_per_order_exceeded"
	UnsupportedMediaType = "unsupported_media_type"
	TeamTooDeep          = "team_too_deep" // Addendum A
	TeamCycle            = "team_cycle"    // Addendum A
	// 401
	Unauthenticated = "unauthenticated"
	// 402
	PaymentDeclined = "payment_declined"
	// 403
	Forbidden = "forbidden"
	// 404
	NotFound = "not_found"
	// 409
	EmailTaken          = "email_taken"
	SlugTaken           = "slug_taken"
	AlreadyMember       = "already_member"
	LastOwner           = "last_owner"
	NoTicketTypes       = "no_ticket_types"
	EventCancelled      = "event_cancelled"
	QuantityBelowSold   = "quantity_below_sold"
	SoldOut             = "sold_out"
	SalesClosed         = "sales_closed"
	IdempotencyConflict = "idempotency_conflict"
	InvalidOrderState   = "invalid_order_state"
	AlreadyRefunded     = "already_refunded"
	TicketCheckedIn     = "ticket_checked_in"
	NotSoldOut          = "not_sold_out"
	AlreadyOnWaitlist   = "already_on_waitlist"
	AlreadyCheckedIn    = "already_checked_in"
	TicketVoid          = "ticket_void"
	TeamNotEmpty        = "team_not_empty" // Addendum A (it reuses already_member above)
	// Addendum B, transfers (they reuse ticket_void and ticket_checked_in above)
	TransferClosed       = "transfer_closed"
	TransferLimitReached = "transfer_limit_reached"
	SeatUnavailable      = "seat_unavailable" // Addendum B, seats
	// 413
	PayloadTooLarge = "payload_too_large"
	// 429
	RateLimited = "rate_limited"
)

// Addendum B, promo codes (piece B2).
const (
	InvalidPromoCode        = "invalid_promo_code"         // 400
	PromoCodeTaken          = "promo_code_taken"           // 409
	PromoCodeExhausted      = "promo_code_exhausted"       // 409
	PromoCodeAlreadyUsed    = "promo_code_already_used"    // 409
	MaxRedemptionsBelowUsed = "max_redemptions_below_used" // 409
)

// Error is an expected failure with a spec error code and a human-readable message.
// The message is sent to the client, so it must never contain secrets.
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// New returns an *Error with the given code and a formatted message.
func New(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Common shorthands.
func NotFoundf(what string) *Error { return New(NotFound, "%s not found", what) }
func Invalid(format string, args ...any) *Error {
	return New(Validation, format, args...)
}
func ForbiddenErr() *Error       { return New(Forbidden, "you are not allowed to do this") }
func UnauthenticatedErr() *Error { return New(Unauthenticated, "missing, invalid or expired token") }
