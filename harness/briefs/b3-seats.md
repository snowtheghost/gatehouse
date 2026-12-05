# Addendum B pieces B1 to B4 (read ALL of this file; your own section is marked)

Read first: docs/ADDENDUM-B.md (the contract, its text wins over this file), DECISIONS.md D24 to D33 (Wren's rulings where B is
silent, incl. error order on order create, null promo = none, codes and seat labels compare without case everywhere including the
idempotency body, every ticket object's new fields, ledger summary fees/tax, waitlist promotions priced, seat map of unseated = 200
empty, transfer errors 404 -> 400 -> 409 void, checked_in, transfer_closed, limit, holder_email stored as sent, buyer views drop the
`code` key for tickets someone else holds, ticket.transferred data {ticket (no code), from_email, to_email}), docs/THREATS.md T29-T36,
docs/SPEC-CHECKLIST.md TB rows, common.md (all rules), LIVE.md. Addendum A still applies: every new ORGANIZER route loads its event
through events.Service.EventForCaller (hidden = 404); public routes and buyers are not team-filtered.

## Shared contracts (so four branches merge)
- Branches/ports/migrations: B1 b1-fees port 18131 project jr-b1 migration 0005_b1_fees.sql; B2 b2-promo 18132 jr-b2 0006_b2_promo.sql;
  B3 b3-seats 18133 jr-b3 0007_b3_seats.sql; B4 b4-transfers 18134 jr-b4 0008_b4_transfers.sql. Never another number or port.
- B1 MERGES FIRST; the others build in parallel from main and `git rebase origin/b1-fees` when its pricing commit is pushed, then
  `git rebase --onto origin/main <b1 commit>` once B1 squash-merges. Conflicts are expected in ticket column lists / ticket JSON structs,
  CreatePromotedOrder, the shared apperr/httpx code table, and webhooks eventTypes: KEEP BOTH SIDES.
- Pricing (B1 owns): `orders.PriceTicket(priceCents, discountCents, feeCents int64, taxBps int) TicketPrice` with PricePaid, Fee, Tax:
  price_paid = price - discount; tax = ((price_paid + fee) * bps + 5000) / 10000 in int64 (per ticket, whole cents, halves up; never on
  the order total, never floats). Order create builds `discounts := map[string]int64{}` (per-ticket discount by ticket type id, empty
  without a promo) right after locking ticket types and prices every line through PriceTicket. B2 fills that map; nothing else does.
  Prices are captured on order_items at create (unit_price_paid_cents, unit_fee_cents, unit_tax_cents) so tickets issued at payment copy
  them and never change after.
- Every ticket object (every struct that renders a ticket: grep `json:"holder_email"`) carries: price_paid_cents, fee_cents, tax_cents,
  refunded_cents (B1), seat (B3, null if unseated), transfer_count (B4). Each piece adds only its own fields.
- New error codes go in the shared apperr/httpx table (one table, like T2 did): B2 its five promo codes, B3 seat_unavailable, B4
  transfer_closed and transfer_limit_reached (reuse ticket_void / ticket_checked_in if they exist, add if not).
- LOCK ORDER (everyone, deadlock free with what is on main): event row -> orders -> ticket types (ascending, LockTicketTypes) -> promo
  row -> tickets/seats. Seats change ONLY while their ticket type is locked (order create, pay, expiry, cancel, refund, event cancel,
  waitlist promotion all already lock ticket types), so a seat can never be held or sold twice and needs no lock of its own. The promo row
  is always locked AFTER ticket types (create, expiry, cancel, event cancel). A transfer locks the event row FOR SHARE, then only its
  ticket row FOR UPDATE (the row check-in and refund lock). Never lock in another order; every race test must also show no 500.
- PR #24's InTx retries a deadlock 3 times: closures must reset outer variables at the top of fn.

## B3 reserved seats
Seated ticket types (`seats` 1..5,000 labels instead of quantity; quantity = len; labels 1-10 [A-Za-z0-9-], unique case-insensitively,
returned as created; both/neither 400; PATCH seats or quantity on seated 400; `seated` on responses; remaining = available). Table of seats
(ticket_type_id, label, label_lower, seq, status available/held/sold, order_id) with UNIQUE (ticket_type_id, label_lower), bulk insert.
Public GET /api/events/{eventId}/ticket-types/{ttId}/seats (published events, paginated {label, status} in created order; unseated = 200
empty). Order lines `seats: [...]` for seated types; 400 validation_error for quantity on seated, seats on unseated, unknown label, a seat
twice (case-insensitive); max_per_order counts seats; any unavailable seat -> nothing held, 409 seat_unavailable; idempotency hash uses the
sorted lower-cased labels. Seats held at create, sold at pay, freed by expiry/cancel/refund/event cancel; a freed seat goes to the first
waiter as a pending order FOR THAT SEAT (extend CreatePromotedOrder) before becoming available. Tickets of seated types carry `seat`;
check-in, attendee list and CSV export show it (export column after ticket_type); CSV import rows for a seated type go to errors.
Tests first: 30 orders racing for overlapping seats (each seat to at most one, every response 201 or 409, never 500 or timeout), freed seat
to the waitlist, seat map statuses through hold, pay, refund, expiry, every 400.

## Every piece
The docker host ONLY via `ssh <docker-host> '<cmd>'` (ship with tar like common.md), your own project and port,
`down -v` when done. Push your branch after every commit (Jan reads along). Wren's B tests land in hidden-tests/ on main: fetch main often and
run them against your port while you build. Before the PR: rebase onto main (B1 merged by then, or onto origin/b1-fees saying so), go vet,
gofmt, go test ./..., EVERY file in hidden-tests/. ONE PR titled "B<n> <name> (Addendum B)" with spec lines covered, race tests seen red,
hidden-test numbers, decisions where B and D24-D33 are silent. Copy your section, cleaned (no LAN addresses or home paths), to
harness/briefs/b<n>-<name>.md. Never push to main, never merge.
