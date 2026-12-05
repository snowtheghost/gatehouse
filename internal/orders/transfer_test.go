package orders

import (
	"testing"
	"time"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
)

func TestCheckTransferOrder(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	open := TransferEvent{Status: "published", StartsAt: now.Add(time.Hour)}
	started := TransferEvent{Status: "published", StartsAt: now}
	draft := TransferEvent{Status: "draft", StartsAt: now.Add(time.Hour)}
	cancelled := TransferEvent{Status: "cancelled", StartsAt: now.Add(time.Hour)}
	tk := func(status string, n int) Ticket {
		return Ticket{HolderEmail: "Ann@Example.com", Status: status, TransferCount: n}
	}
	for _, tc := range []struct {
		name string
		t    Ticket
		ev   TransferEvent
		to   string
		want string
	}{
		{"ok", tk(TicketValid, 0), open, "bob@example.com", ""},
		{"ok at two", tk(TicketValid, 2), open, "bob@example.com", ""},
		{"bad email", tk(TicketVoid, 3), started, "bob", apperr.Validation},
		{"empty email", tk(TicketValid, 0), open, "", apperr.Validation},
		{"space", tk(TicketValid, 0), open, " bob@example.com", apperr.Validation},
		{"own email", tk(TicketValid, 0), open, "Ann@Example.com", apperr.Validation},
		{"own email other case", tk(TicketVoid, 3), started, "ann@EXAMPLE.com", apperr.Validation},
		{"void first", tk(TicketVoid, 3), started, "bob@example.com", apperr.TicketVoid},
		{"void on a cancelled event", tk(TicketVoid, 0), cancelled, "bob@example.com", apperr.TicketVoid},
		{"checked in", tk(TicketCheckedIn, 3), started, "bob@example.com", apperr.TicketCheckedIn},
		{"started", tk(TicketValid, 3), started, "bob@example.com", apperr.TransferClosed},
		{"draft", tk(TicketValid, 0), draft, "bob@example.com", apperr.TransferClosed},
		{"cancelled", tk(TicketValid, 0), cancelled, "bob@example.com", apperr.TransferClosed},
		{"limit", tk(TicketValid, 3), open, "bob@example.com", apperr.TransferLimitReached},
	} {
		if got := code(CheckTransfer(tc.t, tc.ev, tc.to, now)); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestBuyerViewHidesOnlyOthersCodes(t *testing.T) {
	ts := []Ticket{{ID: "a", HolderEmail: "BUYER@example.com", Code: "c1"}, {ID: "b", HolderEmail: "new@example.com", Code: "c2"}}
	got := BuyerView(ts, "buyer@example.com")
	if got[0].Code != "c1" || got[1].Code != "" || got[1].HolderEmail != "new@example.com" {
		t.Fatalf("BuyerView: %+v", got)
	}
	if ts[1].Code != "c2" {
		t.Fatal("BuyerView changed its input")
	}
}
