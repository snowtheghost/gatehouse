# Piece 5: pay and cancel orders. Domain folder: internal/payments (ledger writes live here too). Branch p5-pay.
Compose project jr-p5, port 18105. Read common.md first. Depends on piece 4 merged.
Spec: "Mock payments", "Expiry and cancellation", the Ledger rules, the Permissions table rows "Pay or cancel an order".
Routes: POST /api/orders/{orderId}/pay {card_number} -> 200 {order, tickets}; POST /api/orders/{orderId}/cancel -> 200 {order}.
Must get right:
- Who: the buyer only. Owner/staff of the event's org who are not the buyer = 403 forbidden; anyone else 404.
- Card 4242424242424242 succeeds; 4000000000000002 = 402 payment_declined and the order stays pending; any other
  value (including non-strings) = 400 invalid_card. Store card_last4 only. NEVER log or store the full number.
- Not pending = 409 invalid_order_state. Past expires_at = 409 invalid_order_state even if still pending.
- Paying twice concurrently: exactly one succeeds. Use UPDATE orders SET status='paid' ... WHERE id=$1 AND
  status='pending' AND expires_at > now() RETURNING inside the transaction; move held -> sold on the ticket types
  (lock ascending), issue one ticket per unit (if piece 4 issues tickets at creation, mark them valid here instead;
  read piece 4), write ONE `payment` ledger entry for the total, and emit order.paid (no codes). One charge, one set of
  tickets, ever.
- Cancel: pending only (else 409 invalid_order_state, also past expires_at), releases held inventory immediately
  through release() (waitlist first).
- Ledger entries: org_id, order_id, type, amount_cents, created_at; append-only.
Tests: 30 concurrent pays of one order -> one 200, the rest 409, one ledger entry; declined card keeps pending;
cancel releases remaining; staff paying someone else's order = 403, stranger = 404.
