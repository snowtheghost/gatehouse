# Piece 3: events and ticket types. Domain folder: internal/events. Branch p3-events. Compose project jr-p3, port 18103.
Read common.md first.
Spec section: "API: events and ticket types" (all routes, Time zones, Rules). Cancelling an event is piece 8: give it
a stub that returns 409 for nothing yet? NO: leave POST .../cancel to piece 8 entirely (do not register it).
Must get right: IANA timezone validation (400 validation_error); local times without offset, format YYYY-MM-DDTHH:MM
(accept :SS too); DST gap = 400 invalid_local_time, DST overlap resolves to the EARLIER instant (Go's time.Date picks
one: verify both cases explicitly, e.g. 2027-03-14T02:30 and 2027-11-07T01:30 in America/Toronto); responses carry
both local and UTC times; ends after starts (400). PATCH changes only sent fields and recomputes UTC if timezone or
local times change. Publish needs at least one ticket type (409 no_ticket_types), publishing twice is 200 no change.
Anything on a cancelled event (edit, publish, add/edit ticket types) is 409 event_cancelled. Public routes
GET /api/events (published only, ?org={slug}, unknown slug = empty list) and GET /api/events/{eventId} (404 unless
published), no auth. Ticket type limits: price_cents 0..100,000,000, quantity 1..1,000,000, max_per_order 1..1,000
default 10, sales_start/sales_end UTC optional. `remaining` = quantity - sold - held (from the counters on the row).
Lowering quantity below sold + held is 409 quantity_below_sold: lock the ticket type row (platform helper) for that
check. Event objects include cover_url (null until piece 11 sets a cover) and status. Public event list must be fast
(p95 < 500 ms with 100 events): one query for the page plus one for their ticket types, no N+1.
