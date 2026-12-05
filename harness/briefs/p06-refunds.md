# Piece 6: refunds and the ledger view. Domain folder: internal/payments (refunds.go etc). Branch p6-refunds.
Compose project jr-p6, port 18106. Read common.md first. Depends on pieces 4 and 5 merged.
Spec: "Refunds" and "Ledger" in full. Owner only (staff 403, non-member 404).
Routes: POST /api/orgs/{orgId}/orders/{orderId}/refunds {ticket_ids} + Idempotency-Key -> 201 {refund, order};
GET /api/orgs/{orgId}/ledger -> 200 {items, next_cursor, summary}.
Must get right: order must belong to the org (scoped loader, else 404); only paid or partially_refunded (409
invalid_order_state); ticket of another order = 400 validation_error; already void = 409 already_refunded;
checked in = 409 ticket_checked_in; if any ticket fails nothing is refunded (check all under lock first). Amount =
sum of those tickets' prices. Tickets -> void, inventory released through release() (sold count down, waitlist
first). Order -> refunded when all its tickets are void, else partially_refunded. ONE `refund` ledger entry per
refund, emit order.refunded. Idempotent with piece 1's helper (scope "refund"); concurrent refunds of the same ticket
under different keys: one wins, the other 409 already_refunded (lock the ticket rows).
Ledger: paginated entries, oldest first; `summary` {gross_cents, refunded_cents, net_cents} over the WHOLE org on
every page, computed with SUM in SQL (fast with 5,000 entries: index ledger(org_id, seq); consider a running total
only if measured slow). gross = every order ever paid; refunded = every ticket price voided by a refund OR an event
cancellation (piece 8 writes those entries through your function: export refundTickets(tx, ...) for it).
Tests: concurrent buy + refund storm then summary == sums; partial then full refund; idempotent replay.
