package promos

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/ids"
)

type Service struct {
	pool   *pgxpool.Pool
	store  Store
	events *events.Service
}

func NewService(pool *pgxpool.Pool, store Store, ev *events.Service) *Service {
	return &Service{pool: pool, store: store, events: ev}
}

// The organizer routes. The event e was loaded by the route through
// events.Service.EventForCaller (404 for another org's event or one the caller's teams do
// not cover, T36), before any 403 or 400.

// Create adds a promo code to e: 400 for any field rule (ticket_type_ids checked against e's
// ticket types), then, holding the event row FOR SHARE (events.ShareEvent: an event cancel
// cannot commit until we do, and orders being placed are not blocked), 409 event_cancelled
// (D26), then 409 promo_code_taken from the unique index.
func (s *Service) Create(ctx context.Context, e events.Event, f Fields) (Promo, error) {
	d, err := s.events.Detail(ctx, e) // ticket types are never deleted or moved, so this read needs no lock
	if err != nil {
		return Promo{}, err
	}
	ttIDs := make([]string, len(d.TicketTypes))
	for i, tt := range d.TicketTypes {
		ttIDs[i] = tt.ID
	}
	p, err := New(ids.New(ids.Promo), e.OrgID, e.ID, f, ttIDs)
	if err != nil {
		return Promo{}, err
	}
	var out Promo
	err = db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		out = Promo{} // InTx may run this again
		locked, err := s.events.ShareEvent(ctx, tx, e.OrgID, e.ID)
		if err != nil {
			return err
		}
		if err := locked.CheckNotCancelled(); err != nil {
			return err
		}
		out, err = s.store.Insert(ctx, tx, p)
		if errors.Is(err, errCodeTaken) {
			return apperr.New(apperr.PromoCodeTaken, "this event already has the code %s", p.Code)
		}
		return err
	})
	return out, err
}

// List is e's promo codes, oldest first, each with its redemptions.
func (s *Service) List(ctx context.Context, e events.Event, after int64, fetch int) ([]Promo, error) {
	return s.store.List(ctx, s.pool, e.OrgID, e.ID, after, fetch)
}

// PromoInEvent is the scoped loader for {promoId}: a code of e, else 404.
func (s *Service) PromoInEvent(ctx context.Context, e events.Event, promoID string) (Promo, error) {
	if !ids.Plausible(promoID) {
		return Promo{}, apperr.NotFoundf("promo code")
	}
	p, err := s.store.Promo(ctx, s.pool, e.OrgID, e.ID, promoID)
	if errors.Is(err, errNoRows) {
		return p, apperr.NotFoundf("promo code")
	}
	return p, err
}

// Update applies a PATCH to p: 400 for a bad value (checked on the loaded row first, so 400
// comes before any 409), then holding the event row FOR SHARE 409 event_cancelled, then
// under the promo row lock (event row first, the order every writer takes them in) 409
// max_redemptions_below_used against the exact redemptions.
func (s *Service) Update(ctx context.Context, p Promo, f Patch) (Promo, error) {
	if _, err := p.Apply(f); err != nil {
		return Promo{}, err
	}
	var out Promo
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		out = Promo{} // InTx may run this again
		e, err := s.events.ShareEvent(ctx, tx, p.OrgID, p.EventID)
		if err != nil {
			return err
		}
		if err := e.CheckNotCancelled(); err != nil {
			return err
		}
		locked, err := s.lock(ctx, tx, p.OrgID, p.ID)
		if err != nil {
			return err
		}
		next, err := locked.Apply(f)
		if err != nil {
			return err
		}
		if err := next.CheckMaxNotBelowUsed(); err != nil {
			return err
		}
		if out, err = s.store.Update(ctx, tx, p.OrgID, next); err != nil {
			return err
		}
		out.Redemptions = locked.Redemptions
		return nil
	})
	return out, err
}

func (s *Service) lock(ctx context.Context, tx db.Q, orgID, promoID string) (Promo, error) {
	p, err := s.store.Lock(ctx, tx, orgID, promoID)
	if errors.Is(err, errNoRows) {
		return p, apperr.NotFoundf("promo code")
	}
	return p, err
}

// Using a code on an order. Orders call these inside the order's own transaction, in the
// order of Wren's D24 and the lock order of b-pieces (event -> orders -> ticket types ->
// promo row).

// Lookup is the 400 step of order create, run early and WITHOUT a lock: code (as sent) must
// be a code of the event that is active, inside its window at now, and apply to one of the
// order's ticket types ttIDs; every failure is the same 400 invalid_promo_code (T35).
func (s *Service) Lookup(ctx context.Context, q db.Q, orgID, eventID, code string, ttIDs []string, now time.Time) (Promo, error) {
	upper, ok := NormalizeCode(code)
	if !ok {
		return Promo{}, ErrInvalid() // cannot be a code of any event
	}
	p, err := s.store.ByCode(ctx, q, orgID, eventID, upper)
	if errors.Is(err, errNoRows) {
		return Promo{}, ErrInvalid()
	}
	if err != nil {
		return Promo{}, err
	}
	return p, p.CheckUsable(ttIDs, now)
}

// Claim is the promo step of order create, inside tx, AFTER the ticket type locks (the
// promo row is always locked after them): it locks p's row and returns it with its exact
// redemptions, checked in D24's order: the code again (a PATCH may have closed it since
// Lookup: 400 invalid_promo_code), then 409 promo_code_already_used when userID holds a
// redemption of it (their first order is pending or was paid: the rows of expired and
// cancelled orders are deleted), then 409 promo_code_exhausted when its redemptions have
// reached max_redemptions. So a user's own redemption outranks the cap. The user's row and
// the count are exact while we hold the lock, because every insert and delete of a
// redemption happens under it. Record follows once the order row exists, in the same tx.
func (s *Service) Claim(ctx context.Context, tx db.Q, p Promo, userID string, ttIDs []string, now time.Time) (Promo, error) {
	locked, err := s.store.Lock(ctx, tx, p.OrgID, p.ID)
	if err != nil {
		return Promo{}, err // never errNoRows: codes are never deleted
	}
	if err := locked.CheckUsable(ttIDs, now); err != nil {
		return Promo{}, err
	}
	used, err := s.store.HasRedeemed(ctx, tx, p.OrgID, p.ID, userID)
	if err != nil {
		return Promo{}, err
	}
	if used {
		return Promo{}, ErrAlreadyUsed()
	}
	if err := locked.CheckRoom(); err != nil {
		return Promo{}, err
	}
	return locked, nil
}

// Record inserts userID's redemption of the claimed code p for orderID, inside the tx that
// holds p's row lock (Claim): one redemption per order, however many tickets it has. The
// primary key (promo_id, user_id) is the last line of defence against a second one.
func (s *Service) Record(ctx context.Context, tx db.Q, p Promo, userID, orderID string) error {
	err := s.store.InsertRedemption(ctx, tx, p.OrgID, p.ID, userID, orderID)
	if errors.Is(err, errAlreadyTaken) {
		return ErrAlreadyUsed()
	}
	return err
}

// Release deletes orderID's redemption, if it has one, inside tx: the order has just left
// pending unpaid (expired or cancelled by its buyer), so the count goes down by one and the
// user may use the code again. The caller holds the order row and its ticket type locks;
// the promo row is locked after them. Refunds never call this.
func (s *Service) Release(ctx context.Context, tx db.Q, orgID, orderID string) error {
	promoID, err := s.store.RedemptionOf(ctx, tx, orgID, orderID)
	if errors.Is(err, errNoRows) {
		return nil // the order used no code
	}
	if err != nil {
		return err
	}
	if _, err := s.store.Lock(ctx, tx, orgID, promoID); err != nil {
		return err
	}
	return s.store.DeleteRedemption(ctx, tx, orgID, orderID)
}

// ReleasePending is Release for event cancel: inside the cancel's tx, which holds the event
// row, every order of the event and every ticket type of it, it locks the event's codes (id
// order) and deletes the redemptions of the orders still pending, which the cancel is about
// to cancel unpaid. Paid orders keep theirs: the cancel refunds them, and refunds never
// release a redemption.
func (s *Service) ReleasePending(ctx context.Context, tx db.Q, orgID, eventID string) error {
	if err := s.store.LockEventCodes(ctx, tx, orgID, eventID); err != nil {
		return err
	}
	return s.store.DeletePendingRedemptions(ctx, tx, orgID, eventID)
}
