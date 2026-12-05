package promos

import (
	"errors"
	"testing"
	"time"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/clock"
)

func opt[T any](v T) events.Opt[T] { return events.Opt[T]{Set: true, Value: &v} }

func code(err error) string {
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return ae.Code
	}
	return ""
}

func TestNormalizeCode(t *testing.T) {
	for in, want := range map[string]string{"save10": "SAVE10", "Ab-9": "AB-9", "ZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZ": "ZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZ"} {
		if got, ok := NormalizeCode(in); !ok || got != want {
			t.Fatalf("%q: %q %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "abc", "SAVE 10", "SAVE_10", "SAVÉ10", "ﬀﬀﬀﬀ", "ZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZ"} {
		if _, ok := NormalizeCode(in); ok {
			t.Fatalf("%q accepted", in)
		}
	}
}

func TestNewValidation(t *testing.T) {
	good := Fields{Code: opt("save10"), DiscountType: opt(Percent), DiscountValue: opt(int64(10))}
	p, err := New("prm_1", "org_1", "evt_1", good, []string{"tt_a"})
	if err != nil || p.Code != "SAVE10" || !p.Active || p.TicketTypeIDs == nil || len(p.TicketTypeIDs) != 0 || p.MaxRedemptions != nil {
		t.Fatalf("%+v %v", p, err)
	}
	bad := []func(f *Fields){
		func(f *Fields) { f.Code = events.Opt[string]{} },
		func(f *Fields) { f.Code = opt("ab") },
		func(f *Fields) { f.DiscountType = opt("fixed") },
		func(f *Fields) { f.DiscountValue = events.Opt[int64]{} },
		func(f *Fields) { f.DiscountValue = opt(int64(0)) },
		func(f *Fields) { f.DiscountValue = opt(int64(101)) },
		func(f *Fields) { f.DiscountType, f.DiscountValue = opt(Amount), opt(int64(0)) },
		func(f *Fields) { f.MaxRedemptions = opt(int64(0)) },
		func(f *Fields) { f.TicketTypeIDs = opt([]string{"tt_other"}) },
		func(f *Fields) { f.StartsAt = opt("nope") },
		func(f *Fields) { f.StartsAt, f.EndsAt = opt("2030-01-02T00:00:00Z"), opt("2030-01-01T00:00:00Z") },
	}
	for i, mod := range bad {
		f := good
		mod(&f)
		if _, err := New("prm_1", "org_1", "evt_1", f, []string{"tt_a"}); code(err) != apperr.Validation {
			t.Fatalf("case %d: %v", i, err)
		}
	}
	f := good
	f.TicketTypeIDs, f.Active, f.DiscountType, f.DiscountValue = opt([]string{"tt_a", "tt_a"}), opt(false), opt(Amount), opt(int64(1_000_000_000))
	if p, err := New("prm_1", "org_1", "evt_1", f, []string{"tt_a"}); err != nil || len(p.TicketTypeIDs) != 1 || p.Active {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestApplyAndMax(t *testing.T) {
	start := clock.T(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))
	p := Promo{StartsAt: &start, Active: true, Redemptions: 3}
	if _, err := p.Apply(Patch{EndsAt: opt("2029-12-31T00:00:00Z")}); code(err) != apperr.Validation {
		t.Fatalf("ends before starts: %v", err)
	}
	if _, err := p.Apply(Patch{Active: events.Opt[bool]{Set: true}}); code(err) != apperr.Validation {
		t.Fatalf("active null: %v", err)
	}
	q, err := p.Apply(Patch{MaxRedemptions: opt(int64(2))})
	if err != nil || code(q.CheckMaxNotBelowUsed()) != apperr.MaxRedemptionsBelowUsed {
		t.Fatalf("below used: %v %v", err, q.CheckMaxNotBelowUsed())
	}
	q, _ = p.Apply(Patch{MaxRedemptions: opt(int64(3))})
	if q.CheckMaxNotBelowUsed() != nil || code(q.CheckRoom()) != apperr.PromoCodeExhausted {
		t.Fatalf("max = used: %v %v", q.CheckMaxNotBelowUsed(), q.CheckRoom())
	}
	q, _ = p.Apply(Patch{MaxRedemptions: events.Opt[int64]{Set: true}}) // null: unlimited
	if q.MaxRedemptions != nil || q.CheckRoom() != nil {
		t.Fatalf("unlimited: %+v", q)
	}
}

func TestCheckUsable(t *testing.T) {
	now := time.Date(2030, 6, 1, 12, 0, 0, 0, time.UTC)
	before, after := clock.T(now.Add(-time.Hour)), clock.T(now.Add(time.Hour))
	at := clock.T(now)
	ok := Promo{Active: true, TicketTypeIDs: []string{"tt_a"}, StartsAt: &before, EndsAt: &after}
	if err := ok.CheckUsable([]string{"tt_b", "tt_a"}, now); err != nil {
		t.Fatal(err)
	}
	cases := []Promo{
		{Active: false},
		{Active: true, StartsAt: &after},
		{Active: true, EndsAt: &before},
		{Active: true, EndsAt: &at}, // ends_at itself is outside
		{Active: true, TicketTypeIDs: []string{"tt_c"}},
	}
	var msg string
	for i, p := range cases {
		err := p.CheckUsable([]string{"tt_a"}, now)
		if code(err) != apperr.InvalidPromoCode {
			t.Fatalf("case %d: %v", i, err)
		}
		if m := err.(*apperr.Error).Message; msg != "" && m != msg {
			t.Fatalf("case %d: message %q differs", i, m)
		} else {
			msg = m
		}
	}
	starts := Promo{Active: true, StartsAt: &at} // starts_at itself is inside
	if err := starts.CheckUsable([]string{"tt_a"}, now); err != nil {
		t.Fatal(err)
	}
}

func TestDiscount(t *testing.T) {
	for _, c := range []struct {
		typ          string
		value, price int64
		want         int64
	}{
		{Percent, 10, 2500, 250}, {Percent, 15, 999, 149}, {Percent, 33, 1, 0}, {Percent, 100, 1234, 1234},
		{Percent, 100, 100_000_000, 100_000_000}, {Amount, 500, 2500, 500}, {Amount, 5000, 2500, 2500}, {Amount, 1, 0, 0},
	} {
		if got := (Promo{DiscountType: c.typ, DiscountValue: c.value}).Discount(c.price); got != c.want {
			t.Fatalf("%s %d of %d = %d, want %d", c.typ, c.value, c.price, got, c.want)
		}
	}
	p := Promo{TicketTypeIDs: []string{"tt_a"}}
	if !p.Eligible("tt_a") || p.Eligible("tt_b") || !(Promo{}).Eligible("tt_b") {
		t.Fatal("eligible")
	}
}
