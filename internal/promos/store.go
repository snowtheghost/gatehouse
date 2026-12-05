package promos

import (
	"context"
	"errors"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

var (
	errNoRows       = errors.New("not found")
	errCodeTaken    = errors.New("code taken")
	errAlreadyTaken = errors.New("user already redeemed this code")
)

// Store is what the promo service needs from storage. Every method takes the org id and
// filters by it in SQL (T2).
type Store interface {
	// Insert stores a new promo code; errCodeTaken when the event already has the code (the
	// unique index decides, so two creates at once cannot both pass).
	Insert(ctx context.Context, q db.Q, p Promo) (Promo, error)
	// Promo is one code of the event with its redemptions; errNoRows.
	Promo(ctx context.Context, q db.Q, orgID, eventID, promoID string) (Promo, error)
	// ByCode is the event's code (already upper case), without its redemptions and without a
	// lock; errNoRows.
	ByCode(ctx context.Context, q db.Q, orgID, eventID, code string) (Promo, error)
	// Lock takes the promo row FOR UPDATE and returns it, then counts its redemptions in a
	// second statement (see store_pg.go); errNoRows.
	Lock(ctx context.Context, q db.Q, orgID, promoID string) (Promo, error)
	Update(ctx context.Context, q db.Q, orgID string, p Promo) (Promo, error) // max_redemptions, ends_at, active
	// List is the event's codes oldest first, up to limit rows with seq > after.
	List(ctx context.Context, q db.Q, orgID, eventID string, after int64, limit int) ([]Promo, error)

	// HasRedeemed reports whether userID holds a redemption of the code.
	HasRedeemed(ctx context.Context, q db.Q, orgID, promoID, userID string) (bool, error)
	// InsertRedemption records one redemption for orderID; errAlreadyTaken from the primary key.
	InsertRedemption(ctx context.Context, q db.Q, orgID, promoID, userID, orderID string) error
	// RedemptionOf is the promo id redeemed by orderID; errNoRows when the order used no code.
	RedemptionOf(ctx context.Context, q db.Q, orgID, orderID string) (string, error)
	DeleteRedemption(ctx context.Context, q db.Q, orgID, orderID string) error
	// LockEventCodes locks every code of the event FOR UPDATE, in id order.
	LockEventCodes(ctx context.Context, q db.Q, orgID, eventID string) error
	// DeletePendingRedemptions deletes the redemptions of the event's pending orders.
	DeletePendingRedemptions(ctx context.Context, q db.Q, orgID, eventID string) error
}
