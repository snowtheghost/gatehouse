package events

import (
	"errors"
	"testing"
	"time"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/clock"
)

func set[T any](v T) Opt[T] { return Opt[T]{Set: true, Value: &v} }

func null[T any]() Opt[T] { return Opt[T]{Set: true} }

func code(err error) string {
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return ae.Code
	}
	if err != nil {
		return "non-apperr: " + err.Error()
	}
	return ""
}

func fields(tz, start, end string) EventFields {
	return EventFields{Title: set("Gig"), Description: set("d"), Timezone: set(tz),
		StartsAtLocal: set(start), EndsAtLocal: set(end)}
}

func utc(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestLocalToUTC(t *testing.T) {
	cases := []struct {
		tz, local, want, code string
	}{
		{"America/Toronto", "2027-06-01T19:00", "2027-06-01T23:00:00Z", ""},    // EDT
		{"America/Toronto", "2027-01-15T19:00", "2027-01-16T00:00:00Z", ""},    // EST
		{"America/Toronto", "2027-06-01T19:00:30", "2027-06-01T23:00:30Z", ""}, // seconds accepted
		{"America/Toronto", "2027-03-14T02:30", "", apperr.InvalidLocalTime},   // DST gap
		{"America/Toronto", "2027-03-14T02:00", "", apperr.InvalidLocalTime},   // first instant of the gap
		{"America/Toronto", "2027-03-14T01:59", "2027-03-14T06:59:00Z", ""},    // just before the gap
		{"America/Toronto", "2027-03-14T03:00", "2027-03-14T07:00:00Z", ""},    // just after the gap
		{"America/Toronto", "2027-11-07T01:30", "2027-11-07T05:30:00Z", ""},    // fold: earlier (EDT)
		{"America/Toronto", "2027-11-07T01:00", "2027-11-07T05:00:00Z", ""},    // fold start: earlier
		{"America/Toronto", "2027-11-07T00:59", "2027-11-07T04:59:00Z", ""},
		{"America/Toronto", "2027-11-07T02:00", "2027-11-07T07:00:00Z", ""},      // after the fold (EST)
		{"Europe/London", "2027-10-31T01:30", "2027-10-31T00:30:00Z", ""},        // fold: BST is earlier
		{"Europe/London", "2027-03-28T01:30", "", apperr.InvalidLocalTime},       // gap
		{"Australia/Lord_Howe", "2027-04-04T01:45", "2027-04-03T14:45:00Z", ""},  // 30-minute fold: +11 first
		{"Australia/Lord_Howe", "2027-10-03T02:15", "", apperr.InvalidLocalTime}, // 30-minute gap
		{"UTC", "2027-06-01T19:00", "2027-06-01T19:00:00Z", ""},
		{"Asia/Kolkata", "2027-06-01T19:00", "2027-06-01T13:30:00Z", ""},
		{"America/Toronto", "2027-06-01 19:00", "", apperr.Validation},
		{"America/Toronto", "2027-06-01T19:00Z", "", apperr.Validation},
		{"America/Toronto", "2027-06-01T19:00-04:00", "", apperr.Validation},
		{"America/Toronto", "2027-06-01T9:00", "", apperr.Validation},
		{"America/Toronto", "2027-6-01T19:00", "", apperr.Validation},
		{"America/Toronto", "2027-02-30T19:00", "", apperr.Validation},
		{"America/Toronto", "2027-06-01T24:00", "", apperr.Validation},
		{"America/Toronto", "2027-06-01T19:00:00.5", "", apperr.Validation},
		{"America/Toronto", "2027-06-01", "", apperr.Validation},
		{"America/Toronto", "", "", apperr.Validation},
		{"America/Toronto", "nope", "", apperr.Validation},
	}
	for _, c := range cases {
		loc, err := LoadZone(c.tz)
		if err != nil {
			t.Fatalf("%s: %v", c.tz, err)
		}
		got, err := LocalToUTC(loc, c.local, "starts_at_local")
		if code(err) != c.code {
			t.Errorf("%s %q: code %q, want %q", c.tz, c.local, code(err), c.code)
			continue
		}
		if c.code == "" && !got.Equal(utc(c.want)) {
			t.Errorf("%s %q: got %s, want %s", c.tz, c.local, got.UTC(), c.want)
		}
	}
}

func TestLoadZone(t *testing.T) {
	for _, ok := range []string{"America/Toronto", "UTC", "Europe/London", "Asia/Kolkata"} {
		if _, err := LoadZone(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "Local", "Mars/Olympus", "../etc/passwd", "/etc/localtime", "America/", "x\x00y"} {
		if _, err := LoadZone(bad); code(err) != apperr.Validation {
			t.Errorf("%q: code %q, want validation_error", bad, code(err))
		}
	}
}

func TestNewEvent(t *testing.T) {
	e, err := NewEvent("evt_1", "org_1", fields("America/Toronto", "2027-06-01T19:00", "2027-06-01T22:00"))
	if err != nil {
		t.Fatal(err)
	}
	if e.Status != Draft || e.ID != "evt_1" || e.OrgID != "org_1" || e.Title != "Gig" || e.Description != "d" ||
		e.Timezone != "America/Toronto" || e.StartsAtLocal != "2027-06-01T19:00" || e.EndsAtLocal != "2027-06-01T22:00" {
		t.Fatalf("event %+v", e)
	}
	if !e.StartsAt.Equal(utc("2027-06-01T23:00:00Z")) || !e.EndsAt.Equal(utc("2027-06-02T02:00:00Z")) {
		t.Fatalf("utc %s %s", e.StartsAt, e.EndsAt)
	}
	if e.CoverURL != nil {
		t.Fatal("cover_url should be nil")
	}

	// description may be omitted or null
	f := fields("UTC", "2027-06-01T19:00", "2027-06-01T22:00")
	f.Description = Opt[string]{}
	if e, err := NewEvent("e", "o", f); err != nil || e.Description != "" {
		t.Fatalf("omitted description: %v %q", err, e.Description)
	}
	f.Description = null[string]()
	if _, err := NewEvent("e", "o", f); err != nil {
		t.Fatalf("null description: %v", err)
	}
}

func TestNewEventValidation(t *testing.T) {
	ok := func() EventFields { return fields("America/Toronto", "2027-06-01T19:00", "2027-06-01T22:00") }
	cases := map[string]struct {
		f    func(EventFields) EventFields
		code string
	}{
		"empty":            {func(EventFields) EventFields { return EventFields{} }, apperr.Validation},
		"no title":         {func(f EventFields) EventFields { f.Title = Opt[string]{}; return f }, apperr.Validation},
		"null title":       {func(f EventFields) EventFields { f.Title = null[string](); return f }, apperr.Validation},
		"blank title":      {func(f EventFields) EventFields { f.Title = set("   "); return f }, apperr.Validation},
		"long title":       {func(f EventFields) EventFields { f.Title = set(string(make([]rune, 201))); return f }, apperr.Validation},
		"no timezone":      {func(f EventFields) EventFields { f.Timezone = Opt[string]{}; return f }, apperr.Validation},
		"bad timezone":     {func(f EventFields) EventFields { f.Timezone = set("Mars/Olympus"); return f }, apperr.Validation},
		"no start":         {func(f EventFields) EventFields { f.StartsAtLocal = Opt[string]{}; return f }, apperr.Validation},
		"no end":           {func(f EventFields) EventFields { f.EndsAtLocal = Opt[string]{}; return f }, apperr.Validation},
		"bad start":        {func(f EventFields) EventFields { f.StartsAtLocal = set("nope"); return f }, apperr.Validation},
		"start in gap":     {func(f EventFields) EventFields { f.StartsAtLocal = set("2027-03-14T02:30"); return f }, apperr.InvalidLocalTime},
		"end in gap":       {func(f EventFields) EventFields { f.EndsAtLocal = set("2027-03-14T02:30"); return f }, apperr.InvalidLocalTime},
		"end equals start": {func(f EventFields) EventFields { f.EndsAtLocal = set("2027-06-01T19:00"); return f }, apperr.Validation},
		"end before start": {func(f EventFields) EventFields { f.EndsAtLocal = set("2027-06-01T18:00"); return f }, apperr.Validation},
		"long description": {func(f EventFields) EventFields { f.Description = set(string(make([]rune, 10001))); return f }, apperr.Validation},
		"bad tz before gap": {func(f EventFields) EventFields {
			f.Timezone = set("Nope/Zone")
			f.StartsAtLocal = set("2027-03-14T02:30")
			return f
		}, apperr.Validation},
	}
	for name, c := range cases {
		if _, err := NewEvent("e", "o", c.f(ok())); code(err) != c.code {
			t.Errorf("%s: code %q, want %q", name, code(err), c.code)
		}
	}
	// The fold resolves to the earlier instant, so 01:30 to 01:45 on fall-back night is a valid 15-minute event.
	if _, err := NewEvent("e", "o", fields("America/Toronto", "2027-11-07T01:30", "2027-11-07T01:45")); err != nil {
		t.Fatal(err)
	}
}

func TestEventApplyChangesOnlySentFields(t *testing.T) {
	e, err := NewEvent("evt_1", "org_1", fields("America/Toronto", "2027-06-01T19:00", "2027-06-01T22:00"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.Apply(EventFields{Title: set("New")})
	if err != nil {
		t.Fatal(err)
	}
	want := e
	want.Title = "New"
	if got != want {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}

	// Changing the timezone recomputes UTC from the stored local times.
	got, err = e.Apply(EventFields{Timezone: set("Europe/London")})
	if err != nil {
		t.Fatal(err)
	}
	if got.StartsAtLocal != "2027-06-01T19:00" || !got.StartsAt.Equal(utc("2027-06-01T18:00:00Z")) ||
		!got.EndsAt.Equal(utc("2027-06-01T21:00:00Z")) {
		t.Fatalf("tz change: %+v", got)
	}

	// Changing one local time recomputes it, the other stays.
	got, err = e.Apply(EventFields{EndsAtLocal: set("2027-06-01T23:30")})
	if err != nil {
		t.Fatal(err)
	}
	if !got.StartsAt.Equal(e.StartsAt.Time) || !got.EndsAt.Equal(utc("2027-06-02T03:30:00Z")) || got.EndsAtLocal != "2027-06-01T23:30" {
		t.Fatalf("end change: %+v", got)
	}

	for name, c := range map[string]struct {
		f    EventFields
		code string
	}{
		"gap":          {EventFields{StartsAtLocal: set("2027-03-14T02:30")}, apperr.InvalidLocalTime},
		"end before":   {EventFields{EndsAtLocal: set("2020-01-01T00:00")}, apperr.Validation},
		"bad tz":       {EventFields{Timezone: set("Nope/Zone")}, apperr.Validation},
		"null title":   {EventFields{Title: null[string]()}, apperr.Validation},
		"null desc":    {EventFields{Description: null[string]()}, apperr.Validation},
		"null tz":      {EventFields{Timezone: null[string]()}, apperr.Validation},
		"null start":   {EventFields{StartsAtLocal: null[string]()}, apperr.Validation},
		"blank title":  {EventFields{Title: set("")}, apperr.Validation},
		"bad end form": {EventFields{EndsAtLocal: set("2027-06-01T22:00Z")}, apperr.Validation},
	} {
		if _, err := e.Apply(c.f); code(err) != c.code {
			t.Errorf("%s: code %q, want %q", name, code(err), c.code)
		}
	}
}

func TestPublish(t *testing.T) {
	draft := Event{Status: Draft}
	if _, err := draft.Publish(false); code(err) != apperr.NoTicketTypes {
		t.Fatalf("no tt: %q", code(err))
	}
	if e, err := draft.Publish(true); err != nil || e.Status != Published {
		t.Fatalf("publish: %v %q", err, e.Status)
	}
	pub := Event{Status: Published, Title: "x"}
	if e, err := pub.Publish(true); err != nil || e != pub {
		t.Fatalf("republish changed: %v %+v", err, e)
	}
	cancelled := Event{Status: Cancelled}
	for _, has := range []bool{false, true} {
		if _, err := cancelled.Publish(has); code(err) != apperr.EventCancelled {
			t.Fatalf("cancelled: %q", code(err))
		}
	}
}

func TestCheckNotCancelled(t *testing.T) {
	if err := (Event{Status: Draft}).CheckNotCancelled(); err != nil {
		t.Fatal(err)
	}
	if err := (Event{Status: Published}).CheckNotCancelled(); err != nil {
		t.Fatal(err)
	}
	if err := (Event{Status: Cancelled}).CheckNotCancelled(); code(err) != apperr.EventCancelled {
		t.Fatalf("code %q", code(err))
	}
}

func ttFields() TicketTypeFields {
	return TicketTypeFields{Name: set("GA"), PriceCents: set[int64](2500), Quantity: set(100)}
}

func TestNewTicketType(t *testing.T) {
	tt, err := NewTicketType("tt_1", "evt_1", ttFields())
	if err != nil {
		t.Fatal(err)
	}
	if tt.ID != "tt_1" || tt.EventID != "evt_1" || tt.Name != "GA" || tt.PriceCents != 2500 || tt.Quantity != 100 ||
		tt.MaxPerOrder != 10 || tt.Remaining != 100 || tt.SalesStart != nil || tt.SalesEnd != nil {
		t.Fatalf("%+v", tt)
	}
	f := ttFields()
	f.MaxPerOrder = null[int]()
	f.SalesStart = null[string]()
	f.SalesEnd = null[string]()
	if tt, err := NewTicketType("tt_1", "evt_1", f); err != nil || tt.MaxPerOrder != 10 || tt.SalesStart != nil {
		t.Fatalf("nulls on create: %v %+v", err, tt)
	}
	f = ttFields()
	f.SalesStart = set("2027-01-01T10:00:00Z")
	f.SalesEnd = set("2027-01-02T10:00:00-05:00")
	tt, err = NewTicketType("tt_1", "evt_1", f)
	if err != nil {
		t.Fatal(err)
	}
	if !tt.SalesStart.Equal(utc("2027-01-01T10:00:00Z")) || !tt.SalesEnd.Equal(utc("2027-01-02T15:00:00Z")) {
		t.Fatalf("sales window %v %v", tt.SalesStart, tt.SalesEnd)
	}
	if got := clock.Format(tt.SalesEnd.Time); got != "2027-01-02T15:00:00.000Z" {
		t.Fatalf("format %s", got)
	}
}

func TestTicketTypeBounds(t *testing.T) {
	good := []func(*TicketTypeFields){
		func(f *TicketTypeFields) { f.PriceCents = set[int64](0) },
		func(f *TicketTypeFields) { f.PriceCents = set[int64](100_000_000) },
		func(f *TicketTypeFields) { f.Quantity = set(1) },
		func(f *TicketTypeFields) { f.Quantity = set(1_000_000) },
		func(f *TicketTypeFields) { f.MaxPerOrder = set(1) },
		func(f *TicketTypeFields) { f.MaxPerOrder = set(1000) },
	}
	for i, g := range good {
		f := ttFields()
		g(&f)
		if _, err := NewTicketType("t", "e", f); err != nil {
			t.Errorf("good %d: %v", i, err)
		}
	}
	bad := map[string]func(*TicketTypeFields){
		"no name":       func(f *TicketTypeFields) { f.Name = Opt[string]{} },
		"blank name":    func(f *TicketTypeFields) { f.Name = set(" ") },
		"long name":     func(f *TicketTypeFields) { f.Name = set(string(make([]rune, 201))) },
		"null name":     func(f *TicketTypeFields) { f.Name = null[string]() },
		"no price":      func(f *TicketTypeFields) { f.PriceCents = Opt[int64]{} },
		"null price":    func(f *TicketTypeFields) { f.PriceCents = null[int64]() },
		"no quantity":   func(f *TicketTypeFields) { f.Quantity = Opt[int]{} },
		"price -1":      func(f *TicketTypeFields) { f.PriceCents = set[int64](-1) },
		"price 1e8+1":   func(f *TicketTypeFields) { f.PriceCents = set[int64](100_000_001) },
		"quantity 0":    func(f *TicketTypeFields) { f.Quantity = set(0) },
		"quantity 1e6+": func(f *TicketTypeFields) { f.Quantity = set(1_000_001) },
		"max 0":         func(f *TicketTypeFields) { f.MaxPerOrder = set(0) },
		"max 1001":      func(f *TicketTypeFields) { f.MaxPerOrder = set(1001) },
		"bad start":     func(f *TicketTypeFields) { f.SalesStart = set("yesterday") },
		"local start":   func(f *TicketTypeFields) { f.SalesStart = set("2027-01-01T10:00") },
		"bad end":       func(f *TicketTypeFields) { f.SalesEnd = set("2027-13-01T10:00:00Z") },
		"end <= start": func(f *TicketTypeFields) {
			f.SalesStart = set("2027-01-01T10:00:00Z")
			f.SalesEnd = set("2027-01-01T10:00:00Z")
		},
	}
	for name, b := range bad {
		f := ttFields()
		b(&f)
		if _, err := NewTicketType("t", "e", f); code(err) != apperr.Validation {
			t.Errorf("%s: code %q", name, code(err))
		}
	}
}

func TestTicketTypeApply(t *testing.T) {
	f := ttFields()
	f.SalesStart = set("2027-01-01T10:00:00Z")
	f.SalesEnd = set("2027-01-05T10:00:00Z")
	tt, err := NewTicketType("tt_1", "evt_1", f)
	if err != nil {
		t.Fatal(err)
	}
	tt.Sold, tt.Held = 30, 20
	tt.Remaining = 50

	got, err := tt.Apply(TicketTypeFields{Name: set("VIP")})
	if err != nil {
		t.Fatal(err)
	}
	want := tt
	want.Name = "VIP"
	if got.Name != "VIP" || got.Quantity != 100 || got.PriceCents != 2500 || got.MaxPerOrder != 10 ||
		got.SalesStart != tt.SalesStart || got.SalesEnd != tt.SalesEnd || got.Remaining != 50 {
		t.Fatalf("name only: %+v", got)
	}

	got, err = tt.Apply(TicketTypeFields{Quantity: set(60)})
	if err != nil || got.Remaining != 10 {
		t.Fatalf("quantity: %v %+v", err, got)
	}
	if err := got.CheckQuantity(); err != nil {
		t.Fatal(err)
	}
	got, _ = tt.Apply(TicketTypeFields{Quantity: set(50)})
	if err := got.CheckQuantity(); err != nil {
		t.Fatalf("exactly sold+held: %v", err)
	}
	got, _ = tt.Apply(TicketTypeFields{Quantity: set(49)})
	if err := got.CheckQuantity(); code(err) != apperr.QuantityBelowSold {
		t.Fatalf("below: %q", code(err))
	}

	// null clears a sales bound; the other stays
	got, err = tt.Apply(TicketTypeFields{SalesEnd: null[string]()})
	if err != nil || got.SalesEnd != nil || got.SalesStart == nil {
		t.Fatalf("clear end: %v %+v", err, got)
	}
	// the merged window is checked
	if _, err := tt.Apply(TicketTypeFields{SalesStart: set("2027-02-01T00:00:00Z")}); code(err) != apperr.Validation {
		t.Fatalf("start after stored end: %q", code(err))
	}
	for name, f := range map[string]TicketTypeFields{
		"null name":     {Name: null[string]()},
		"null price":    {PriceCents: null[int64]()},
		"null quantity": {Quantity: null[int]()},
		"null max":      {MaxPerOrder: null[int]()},
		"quantity 0":    {Quantity: set(0)},
		"price -1":      {PriceCents: set[int64](-1)},
		"max 1001":      {MaxPerOrder: set(1001)},
	} {
		if _, err := tt.Apply(f); code(err) != apperr.Validation {
			t.Errorf("%s: code %q", name, code(err))
		}
	}
}

// Addendum B: "tax_rate_bps | Integer from 0 to 2,500. Defaults to 0" on events, and
// "fee_cents | Integer from 0 to 100,000,000. Defaults to 0" on ticket types, both settable on
// create and PATCH. null is refused like price_cents.
func TestFeeAndTaxRateBounds(t *testing.T) {
	ef := func() EventFields { return fields("UTC", "2027-06-01T19:00", "2027-06-01T22:00") }
	if e, err := NewEvent("e", "o", ef()); err != nil || e.TaxRateBps != 0 {
		t.Fatalf("default tax: %v %d", err, e.TaxRateBps)
	}
	for _, bps := range []int{0, 1, 2500} {
		f := ef()
		f.TaxRateBps = set(bps)
		if e, err := NewEvent("e", "o", f); err != nil || e.TaxRateBps != bps {
			t.Errorf("tax %d: %v", bps, err)
		}
	}
	for name, o := range map[string]Opt[int]{"-1": set(-1), "2501": set(2501), "null": null[int]()} {
		f := ef()
		f.TaxRateBps = o
		if _, err := NewEvent("e", "o", f); code(err) != apperr.Validation {
			t.Errorf("tax %s: %q", name, code(err))
		}
		if _, err := (Event{Title: "x"}).Apply(EventFields{TaxRateBps: o}); code(err) != apperr.Validation {
			t.Errorf("PATCH tax %s: %q", name, code(err))
		}
	}
	if e, err := (Event{Title: "x", TaxRateBps: 1300}).Apply(EventFields{Title: set("y")}); err != nil || e.TaxRateBps != 1300 {
		t.Fatalf("PATCH without tax_rate_bps changed it: %v %d", err, e.TaxRateBps)
	}

	if tt, err := NewTicketType("t", "e", ttFields()); err != nil || tt.FeeCents != 0 {
		t.Fatalf("default fee: %v %d", err, tt.FeeCents)
	}
	for _, fee := range []int64{0, 1, 100_000_000} {
		f := ttFields()
		f.FeeCents = set(fee)
		if tt, err := NewTicketType("t", "e", f); err != nil || tt.FeeCents != fee {
			t.Errorf("fee %d: %v", fee, err)
		}
	}
	for name, o := range map[string]Opt[int64]{"-1": set[int64](-1), "1e8+1": set[int64](100_000_001), "null": null[int64]()} {
		f := ttFields()
		f.FeeCents = o
		if _, err := NewTicketType("t", "e", f); code(err) != apperr.Validation {
			t.Errorf("fee %s: %q", name, code(err))
		}
		if _, err := (TicketType{Name: "x", Quantity: 1, MaxPerOrder: 1}).Apply(TicketTypeFields{FeeCents: o}); code(err) != apperr.Validation {
			t.Errorf("PATCH fee %s: %q", name, code(err))
		}
	}
}
