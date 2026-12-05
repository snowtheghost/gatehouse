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

## B1 fees and tax (merges first)
fee_cents on ticket types (0..100,000,000, default 0, create + PATCH, in public ticket type responses); tax_rate_bps on events (0..2,500,
default 0, create + PATCH, in public event responses). PriceTicket + discounts map + captured prices as above; orders return
subtotal_cents, discount_cents, fees_cents, tax_cents, total_cents (sums over tickets; total = subtotal - discount + fees + tax). An order
is free (paid at once, no ledger entry as before) only when total_cents is 0: price 0 with a fee is pending. Waitlist promotions priced the
same with no promo, paid outright only at total 0. CSV tickets: price, fee, tax all 0. Changing price, fee or tax never touches existing
orders. Refund route: each ticket returns price_paid + tax (fee kept); event cancel (RefundAllTickets path) returns price_paid + fee + tax:
give it an explicit flag, do not guess from context. Each voided ticket records refunded_cents (comps 0); refund amount_cents = sum.
Ledger: payment entry = order total_cents; summary gains fees_cents and tax_cents per Wren's D-ruling (tax on paid non-void tickets; fees on
paid tickets minus fees returned by an event cancel), computed in SQL with the same lead filter as the pages; gross, refunded, net as the
addendum states. Tests first (seen red): exact rounding cases (two tickets at 1250 with 1300 bps vs one at 2500; a .5 cent case), refund
keeps fee vs event cancel returns it, free vs fee-only orders, ledger sums after mixed refunds and a cancel, prices frozen after PATCH.

## Every piece
The docker host ONLY via `ssh <docker-host> '<cmd>'` (ship with tar like common.md), your own project and port,
`down -v` when done. Push your branch after every commit (Jan reads along). Wren's B tests land in hidden-tests/ on main: fetch main often and
run them against your port while you build. Before the PR: rebase onto main (B1 merged by then, or onto origin/b1-fees saying so), go vet,
gofmt, go test ./..., EVERY file in hidden-tests/. ONE PR titled "B<n> <name> (Addendum B)" with spec lines covered, race tests seen red,
hidden-test numbers, decisions where B and D24-D33 are silent. Copy your section, cleaned (no LAN addresses or home paths), to
harness/briefs/b<n>-<name>.md. Never push to main, never merge.

