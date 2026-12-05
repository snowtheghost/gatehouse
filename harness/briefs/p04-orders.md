# Piece 4: create orders, idempotency, holds, expiry. Domain folder: internal/orders. Branch p4-orders.
Compose project jr-p4, port 18104. Read common.md first. THE MOST EXPENSIVE PIECE: overselling even once is the worst
bug in the scoring, and the tests hammer it with concurrent requests.
Spec: "API: orders and payments" (Creating an order, Idempotency, Expiry and cancellation, Tickets) plus the
GET routes: GET /api/orders/{orderId}, GET /api/me/orders, GET /api/me/tickets, GET /api/orgs/{orgId}/orders.
Pay and cancel are piece 5: do not register them.
POST /api/events/{eventId}/orders {items:[{ticket_type_id, quantity}]} + Idempotency-Key header -> 201 {order, tickets}.
Must get right:
- Published events only (draft, cancelled, unknown = 404). Ticket type not of this event = 400 validation_error.
  quantity a positive integer (400 otherwise); empty items = 400.
- Lines for the same ticket type are summed; total over max_per_order = 400 max_per_order_exceeded.
- Outside the sales window or after the event started = 409 sales_closed (sales close at starts_at even without
  sales_end; before sales_start is closed).
- All or nothing: in ONE transaction lock the ticket types (platform helper, ascending id), check remaining =
  quantity - sold - held for every line, then bump `held` and insert the order. Any line short = 409 sold_out and
  nothing held. Also: if the waitlist for a ticket type is non-empty, its released units are not on public sale
  (spec: released inventory goes back on public sale only when the waitlist is empty): count waitlist promotions
  correctly through piece 1's release semantics; read that code.
- expires_at = now + ORDER_HOLD_SECONDS. Total 0 = created directly as `paid`, tickets issued now (sold, not held),
  no ledger entry. Tickets: one per unit, random >=128-bit code, holder_email = buyer email, status valid.
- Idempotency through piece 1's helper, scope "order": same key + same body (canonical: lines merged by ticket type
  and sorted, so order/splitting don't matter) = original status and body, nothing new; different body = 409
  idempotency_conflict; a failed request does not use up the key; 50 concurrent same-key requests = exactly one order.
  Key 1..255 printable ASCII else 400; missing = 400.
- EXPIRY: a worker (in the same process, started from main) that every second moves pending orders past expires_at
  to `expired` with UPDATE ... WHERE status='pending' AND expires_at <= now() ... FOR UPDATE SKIP LOCKED, and releases
  their held units through release() (waitlist first). Also make reads correct without the worker: an order past
  expires_at must never be payable (piece 5 checks expires_at directly) and `remaining` must not count expired holds
  for long (worker interval 1 s is fine; document).
- Visibility: GET /api/orders/{id} for the buyer, or owner/staff of the event's org; anyone else 404 (scoped loader).
  Lists paginated, oldest first, default limit 50; the org order list must be fast (index on event/org + seq).
- Order object: id, event_id, user_id, status, items [{ticket_type_id, quantity, unit_price_cents}], total_cents,
  expires_at, created_at, card_last4 (null). Ticket object: id, order_id, ticket_type_id, event_id, holder_email,
  holder_name (null), code, status, checked_in_at. Codes visible to the buyer in their order and /me/tickets.
Tests: 50 parallel buyers for a ticket type with quantity 10 -> exactly 10 units sold/held, the rest 409 sold_out,
remaining never negative; same-key concurrency -> one order; expiry with ORDER_HOLD_SECONDS=2 in an override env.
