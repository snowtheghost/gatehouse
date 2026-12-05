package orders_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/orders"
	"github.com/snowtheghost/gatehouse/internal/orgs"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/dbtest"
	"github.com/snowtheghost/gatehouse/internal/teams"
	"github.com/snowtheghost/gatehouse/internal/webhooks"
)

func notFound(t *testing.T, what string, err error) {
	t.Helper()
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != apperr.NotFound {
		t.Fatalf("%s: want not_found, got %v", what, err)
	}
}

// Every scoped loader answers 404 for an object of another org (T2).
func TestScopedLoadersRefuseOtherOrgs(t *testing.T) {
	pool := dbtest.Pool(t)
	ctx := context.Background()
	ev := events.NewService(pool, events.PG{})
	ord := orders.NewService(pool, orders.PG{}, time.Minute)
	wh := webhooks.NewService(pool, webhooks.PG{})
	og := orgs.NewService(pool, orgs.PG{}, nil)               // MemberRole only; nil identity service is never used
	ord.Wire(ev, wh, nil, teams.NewService(pool, teams.PG{})) // OrderVisibleTo reads the team scope

	ownerA, ownerB, staffA, buyer, stranger := dbtest.User(t, pool), dbtest.User(t, pool), dbtest.User(t, pool), dbtest.User(t, pool), dbtest.User(t, pool)
	orgA, orgB := dbtest.Org(t, pool, ownerA), dbtest.Org(t, pool, ownerB)
	dbtest.Member(t, pool, orgA, staffA, "staff")
	evtA, evtB := dbtest.Event(t, pool, orgA, events.Draft), dbtest.Event(t, pool, orgB, events.Published)
	ttA := dbtest.TicketType(t, pool, evtA, 100, 5, 0, 0)
	orderA := dbtest.Order(t, pool, orgA, evtA, buyer, orders.Pending)
	hookA := dbtest.Webhook(t, pool, orgA, webhooks.OrderPaid)

	// membership
	if r, err := og.MemberRole(ctx, orgA, staffA); err != nil || r != "staff" {
		t.Fatalf("staff role: %v %v", r, err)
	}
	_, err := og.MemberRole(ctx, orgA, ownerB)
	notFound(t, "non-member", err)
	_, err = og.MemberRole(ctx, "org_doesnotexist", ownerA)
	notFound(t, "unknown org", err)

	// events and ticket types
	if e, err := ev.EventInOrg(ctx, pool, orgA, evtA); err != nil || e.ID != evtA || e.Status != events.Draft || e.CoverURL != nil {
		t.Fatalf("own event: %+v %v", e, err)
	}
	_, err = ev.EventInOrg(ctx, pool, orgA, evtB)
	notFound(t, "other org's event", err)
	_, err = ev.EventInOrg(ctx, pool, orgA, "../../etc")
	notFound(t, "junk id", err)
	if tt, err := ev.TicketTypeInEvent(ctx, pool, evtA, ttA); err != nil || tt.Remaining != 5 || tt.OrgID != orgA {
		t.Fatalf("own tt: %+v %v", tt, err)
	}
	_, err = ev.TicketTypeInEvent(ctx, pool, evtB, ttA)
	notFound(t, "tt of another event", err)

	// orders
	if _, err := ord.OrderInOrg(ctx, pool, orgA, orderA); err != nil {
		t.Fatalf("own order: %v", err)
	}
	_, err = ord.OrderInOrg(ctx, pool, orgB, orderA)
	notFound(t, "order via other org", err)
	for _, c := range []struct {
		user          string
		buyer, member bool
	}{{buyer, true, false}, {ownerA, false, true}, {staffA, false, true}} {
		o, a, err := ord.OrderVisibleTo(ctx, pool, c.user, orderA)
		if err != nil || o.ID != orderA || a.Buyer != c.buyer || a.Member != c.member {
			t.Fatalf("visible to %s: %+v %+v %v", c.user, o, a, err)
		}
	}
	for _, u := range []string{stranger, ownerB} {
		_, _, err = ord.OrderVisibleTo(ctx, pool, u, orderA)
		notFound(t, "order for outsider", err)
	}
	_, err = ord.TicketInOrder(ctx, pool, orderA, "tkt_nope")
	notFound(t, "unknown ticket", err)

	// webhooks
	if w, err := wh.WebhookInOrg(ctx, pool, orgA, hookA); err != nil || w.Secret != "s" {
		t.Fatalf("own webhook: %v", err)
	}
	_, err = wh.WebhookInOrg(ctx, pool, orgB, hookA)
	notFound(t, "other org's webhook", err)
}

// LockTicketTypes dedupes, sorts and returns fresh counters, and never locks or returns
// another event's ticket type (T2, T20).
func TestLockTicketTypes(t *testing.T) {
	pool := dbtest.Pool(t)
	ctx := context.Background()
	ev := events.NewService(pool, events.PG{})
	org := dbtest.Org(t, pool, dbtest.User(t, pool))
	evt, other := dbtest.Event(t, pool, org, events.Published), dbtest.Event(t, pool, org, events.Published)
	a, b := dbtest.TicketType(t, pool, evt, 100, 5, 1, 2), dbtest.TicketType(t, pool, evt, 100, 5, 0, 0)
	c := dbtest.TicketType(t, pool, other, 100, 5, 0, 0)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	got, err := ev.LockTicketTypes(ctx, tx, evt, []string{b, a, c, b, "tt_missing"})
	if err != nil || len(got) != 2 || got[0].ID > got[1].ID || got[0].ID == c || got[1].ID == c {
		t.Fatalf("lock: %v %+v", err, got)
	}
	for _, tt := range got {
		if tt.ID == a && tt.Remaining != 2 {
			t.Fatalf("remaining %d", tt.Remaining)
		}
	}
}
