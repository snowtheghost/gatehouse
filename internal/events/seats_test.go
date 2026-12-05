package events

import (
	"fmt"
	"testing"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
)

// "Create it with seats: a list of 1 to 5,000 seat labels, instead of quantity. Its quantity
// is the number of seats." "Sending both seats and quantity, or neither, returns 400."
func TestNewSeatedTicketType(t *testing.T) {
	f := ttFields()
	f.Quantity = Opt[int]{}
	f.Seats = set([]string{"A1", "bal-3", "Z"})
	tt, err := NewTicketType("tt_1", "evt_1", f)
	if err != nil || !tt.Seated || tt.Quantity != 3 || tt.Remaining != 3 || fmt.Sprint(tt.Seats) != "[A1 bal-3 Z]" {
		t.Fatalf("%v %+v", err, tt)
	}
	f.Quantity = null[int]() // null counts as not sent
	if tt, err := NewTicketType("tt_1", "evt_1", f); err != nil || tt.Quantity != 3 {
		t.Fatalf("seats with quantity null: %v %+v", err, tt)
	}
	if tt, err := NewTicketType("tt_1", "evt_1", ttFields()); err != nil || tt.Seated {
		t.Fatalf("unseated: %v %+v", err, tt)
	}
	both := ttFields()
	both.Seats = set([]string{"A1"})
	neither := ttFields()
	neither.Quantity = Opt[int]{}
	nullSeats := ttFields()
	nullSeats.Quantity, nullSeats.Seats = Opt[int]{}, null[[]string]()
	for name, f := range map[string]TicketTypeFields{"both": both, "neither": neither, "null seats only": nullSeats} {
		if _, err := NewTicketType("t", "e", f); code(err) != apperr.Validation {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// "Labels are 1 to 10 characters: letters, digits and hyphens ... unique within the ticket
// type ... ignoring case" (D25: "a1" and "A1" in one create list is 400).
func TestCheckSeatLabels(t *testing.T) {
	max := make([]string, 5000)
	for i := range max {
		max[i] = fmt.Sprintf("S%d", i)
	}
	for _, ok := range [][]string{{"A"}, {"ABCDEFGHIJ", "a-1", "-"}, max} {
		if err := CheckSeatLabels(ok); err != nil {
			t.Errorf("%d labels: %v", len(ok), err)
		}
	}
	for _, bad := range [][]string{nil, {}, append(max, "X"), {""}, {"ABCDEFGHIJK"}, {"A 1"}, {"A_1"}, {"Ä"},
		{"A1", "a1"}, {"x", "y", "x"}, {"A1\n"}} {
		if code(CheckSeatLabels(bad)) != apperr.Validation {
			t.Errorf("%q: want 400", bad)
		}
	}
}

// "Seats can't be changed after the ticket type is created. PATCH with seats or quantity on a
// seated ticket type returns 400."
func TestApplySeated(t *testing.T) {
	seated := TicketType{Name: "S", Quantity: 2, MaxPerOrder: 10, Seated: true}
	plain := TicketType{Name: "P", Quantity: 2, MaxPerOrder: 10}
	for name, c := range map[string]struct {
		tt TicketType
		f  TicketTypeFields
	}{
		"seats on seated":      {seated, TicketTypeFields{Seats: set([]string{"A1"})}},
		"seats null on seated": {seated, TicketTypeFields{Seats: null[[]string]()}},
		"quantity on seated":   {seated, TicketTypeFields{Quantity: set(2)}},
		"quantity null seated": {seated, TicketTypeFields{Quantity: null[int]()}},
		"seats on unseated":    {plain, TicketTypeFields{Seats: set([]string{"A1"})}},
	} {
		if _, err := c.tt.Apply(c.f); code(err) != apperr.Validation {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got, err := seated.Apply(TicketTypeFields{Name: set("Stalls"), PriceCents: set(int64(10))}); err != nil || got.Name != "Stalls" || !got.Seated {
		t.Fatalf("PATCH other fields of a seated type: %v %+v", err, got)
	}
}

func TestSeatKey(t *testing.T) {
	if SeatKey("BaL-3") != "bal-3" || !ValidSeatLabel("BaL-3") || ValidSeatLabel("bal 3") {
		t.Fatal("seat keys")
	}
}
