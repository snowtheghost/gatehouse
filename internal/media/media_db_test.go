package media

import (
	"context"
	"testing"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/platform/dbtest"
)

// Event objects carry cover_url: null without a cover, and exactly URL(id) once one is
// stored. The events store renders it from the cover columns this domain writes, so this
// test pins the contract between the two domains.
func TestEventObjectsCarryCoverURL(t *testing.T) {
	pool := dbtest.Pool(t)
	ev := events.NewService(pool, events.PG{})
	svc := NewService(pool, PG{}, ev)
	ctx := context.Background()
	org := dbtest.Org(t, pool, dbtest.User(t, pool))
	id := dbtest.Event(t, pool, org, events.Draft)

	e, err := ev.EventInOrg(ctx, pool, org, id)
	if err != nil || e.CoverURL != nil {
		t.Fatalf("before upload: cover_url %v, err %v", e.CoverURL, err)
	}
	url, err := svc.SetCover(ctx, org, id, pngMagic)
	if err != nil {
		t.Fatal(err)
	}
	e, err = ev.EventInOrg(ctx, pool, org, id)
	if err != nil || e.CoverURL == nil || *e.CoverURL != url || url != URL(id) {
		t.Fatalf("after upload: cover_url %v, upload returned %q, err %v", e.CoverURL, url, err)
	}
}

// The store never writes another org's event: SetCover through the wrong org is 404 and
// leaves the event without a cover.
func TestSetCoverIsScopedToTheOrg(t *testing.T) {
	pool := dbtest.Pool(t)
	ev := events.NewService(pool, events.PG{})
	svc := NewService(pool, PG{}, ev)
	ctx := context.Background()
	orgA := dbtest.Org(t, pool, dbtest.User(t, pool))
	orgB := dbtest.Org(t, pool, dbtest.User(t, pool))
	idB := dbtest.Event(t, pool, orgB, events.Published)

	if _, err := svc.SetCover(ctx, orgA, idB, pngMagic); code(err) != "not_found" {
		t.Fatalf("cross-org SetCover: %v", err)
	}
	if _, err := svc.PublishedCover(ctx, idB); code(err) != "not_found" {
		t.Fatalf("cover appeared on the other org's event: %v", err)
	}
}
