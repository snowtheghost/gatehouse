package events

import (
	"regexp"
	"strings"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
)

// Reserved seats (Addendum B, section 3). A seat belongs to a seated ticket type and is
// available, held (by a pending order) or sold (to a paid order). Every seat change happens
// inside a transaction that holds its ticket type's row lock (LockTicketTypes), the lock that
// every sold/held counter change takes too: order create, pay, expiry, cancel, refund, event
// cancel and waitlist promotion. So a seat can never be held or sold twice, and needs no lock
// of its own.

// Seat statuses.
const (
	SeatAvailable = "available"
	SeatHeld      = "held"
	SeatSold      = "sold"
)

// Seat is one entry of the public seat map: the label as created and its status.
type Seat struct {
	Seq    int64  `json:"-"`
	Label  string `json:"label"`
	Status string `json:"status"`
}

// Seat limits: "a list of 1 to 5,000 seat labels"; "Labels are 1 to 10 characters: letters,
// digits and hyphens".
const (
	minSeats = 1
	maxSeats = 5_000
)

var seatLabelRe = regexp.MustCompile(`^[A-Za-z0-9-]{1,10}$`)

// SeatKey is how labels compare: ignoring case ("orders match them, ignoring case"; D25).
// Labels are ASCII only, so lower-casing is exact; the database's label_lower is lower(label).
func SeatKey(label string) string { return strings.ToLower(label) }

// ValidSeatLabel reports whether label is 1 to 10 letters, digits or hyphens.
func ValidSeatLabel(label string) bool { return seatLabelRe.MatchString(label) }

// CheckSeatLabels is the 400 step for a seated type's seats: 1 to 5,000 valid labels, unique
// ignoring case (D25: "a1" and "A1" in one list is 400).
func CheckSeatLabels(labels []string) error {
	if len(labels) < minSeats || len(labels) > maxSeats {
		return apperr.Invalid("seats must be a list of %d to %d seat labels", minSeats, maxSeats)
	}
	seen := make(map[string]bool, len(labels))
	for _, l := range labels {
		if !ValidSeatLabel(l) {
			return apperr.Invalid("seat labels must be 1 to 10 letters, digits or hyphens")
		}
		if seen[SeatKey(l)] {
			return apperr.Invalid("seat %s is listed twice (labels are unique ignoring case)", l)
		}
		seen[SeatKey(l)] = true
	}
	return nil
}

// errSeatUnavailable is "If any requested seat isn't available, nothing is held and the
// response is 409 seat_unavailable".
func errSeatUnavailable() error {
	return apperr.New(apperr.SeatUnavailable, "a requested seat is not available")
}
