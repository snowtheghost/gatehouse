package events

import (
	"context"
	"errors"
	"fmt"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/ids"
)

// The seat use cases. Orders, payments and the waitlist call the ones that change seats
// inside their own transaction, while holding the ticket type's row lock (LockTicketTypes):
// the lock that makes every seat change, like every counter change, happen one at a time.

// SeatTicketType is the load step of the public seat map: the ticket type ttID of eventID,
// 404 unless the event is published and ttID is one of its ticket types.
func (s *Service) SeatTicketType(ctx context.Context, eventID, ttID string) (TicketType, error) {
	if !ids.Plausible(eventID) {
		return TicketType{}, apperr.NotFoundf("event")
	}
	if _, err := s.store.PublishedEvent(ctx, s.pool, eventID); errors.Is(err, errNoRows) {
		return TicketType{}, apperr.NotFoundf("event")
	} else if err != nil {
		return TicketType{}, err
	}
	return s.TicketTypeInEvent(ctx, s.pool, eventID, ttID)
}

// Seats is one page of tt's seat map, in the order the seats were created. An unseated type
// has none: 200 with an empty list (D30).
func (s *Service) Seats(ctx context.Context, tt TicketType, after int64, fetch int) ([]Seat, error) {
	if !tt.Seated {
		return []Seat{}, nil
	}
	return s.store.Seats(ctx, s.pool, tt.ID, after, fetch)
}

// CheckSeatsExist is the 400 step of an order line's seats (keys, distinct): every one must
// be a seat of ttID ("an unknown label ... returns 400 validation_error"). Seats never change
// after create, so this needs no lock.
func (s *Service) CheckSeatsExist(ctx context.Context, q db.Q, ttID string, keys []string) error {
	n, err := s.store.CountSeats(ctx, q, ttID, keys)
	if err == nil && n != len(keys) {
		return apperr.Invalid("unknown seat label for this ticket type")
	}
	return err
}

// CheckSeatsAvailable is the 409 step of an order line's seats (keys, distinct, all seats of
// ttID, which the caller has LOCKED): 409 seat_unavailable unless every one is available
// ("If any requested seat isn't available, nothing is held and the response is 409
// seat_unavailable"). It only reads. Seats change only under the ticket type lock, so the
// answer holds until the caller's transaction ends, and HoldSeats then takes them.
func (s *Service) CheckSeatsAvailable(ctx context.Context, tx db.Q, ttID string, keys []string) error {
	n, err := s.store.CountAvailableSeats(ctx, tx, ttID, keys)
	if err == nil && n != len(keys) {
		return errSeatUnavailable()
	}
	return err
}

// HoldSeats takes the seats keys (distinct) of ttID, LOCKED by the caller, for orderID: held
// for a pending order, sold for a paid one. 409 seat_unavailable unless every one of them was
// available; the caller's transaction then rolls back, so nothing is held. It returns their
// labels as created, in seat map order.
func (s *Service) HoldSeats(ctx context.Context, tx db.Q, ttID, orderID string, keys []string, status string) ([]string, error) {
	got, err := s.store.TakeSeats(ctx, tx, ttID, orderID, keys, status)
	if err == nil && len(got) != len(keys) {
		return nil, errSeatUnavailable()
	}
	return got, err
}

// TakeFreeSeat gives the first available seat of ttID, LOCKED by the caller, to orderID (a
// waitlist promotion), held or sold, and returns its label. The caller has just freed the
// seat it is releasing, and a seated type has a waitlist only while it has no available seat
// (joining needs remaining 0, and seats never change), so this is that freed seat.
func (s *Service) TakeFreeSeat(ctx context.Context, tx db.Q, ttID, orderID, status string) (string, error) {
	label, err := s.store.TakeFirstSeat(ctx, tx, ttID, orderID, status)
	if err == nil && label == "" { // never: a unit is released only after its seat was freed
		return "", fmt.Errorf("waitlist promotion: ticket type %s has no available seat", ttID)
	}
	return label, err
}

// SellSeats moves orderID's n held seats of ttID, LOCKED by the caller, to sold when the
// order is paid, and returns their labels in seat map order.
func (s *Service) SellSeats(ctx context.Context, tx db.Q, ttID, orderID string, n int) ([]string, error) {
	got, err := s.store.SellSeats(ctx, tx, ttID, orderID)
	if err == nil && len(got) != n { // never: the order held exactly n seats of this type
		return nil, fmt.Errorf("pay order %s: %d of %d seats were held", orderID, len(got), n)
	}
	return got, err
}

// FreeOrderSeats makes every seat orderID holds available again, when it expires or is
// cancelled. The caller holds the locks of the order's ticket types and releases their
// units through Release next (which may give a freed seat to the waitlist).
func (s *Service) FreeOrderSeats(ctx context.Context, tx db.Q, orderID string) error {
	_, err := s.store.FreeOrderSeats(ctx, tx, orderID)
	return err
}

// FreeSoldSeats makes the seats (labels) of tickets of ttID that orderID bought available
// again, when a refund voids them. The caller holds ttID's lock and releases the units
// through Release next.
func (s *Service) FreeSoldSeats(ctx context.Context, tx db.Q, ttID, orderID string, labels []string) error {
	keys := make([]string, len(labels))
	for i, l := range labels {
		keys[i] = SeatKey(l)
	}
	n, err := s.store.FreeSoldSeats(ctx, tx, ttID, orderID, keys)
	if err == nil && n != len(keys) { // never: each voided ticket's seat was sold to its order
		return fmt.Errorf("refund order %s: freed %d of %d seats", orderID, n, len(keys))
	}
	return err
}
