# Piece 8: event cancellation cascade. Domain folder: internal/events (cancel.go) calling payments/orders/waitlist
services. Branch p8-cancel. Compose project jr-p8, port 18108. Read common.md first. Depends on 4, 5, 6, 7 merged.
Spec: the "Cancelling an event" rule under events, plus Permissions (owner only: staff 403, non-member 404).
Route: POST /api/orgs/{orgId}/events/{eventId}/cancel -> 200 {event}.
In ONE transaction: lock the event row with SELECT ... FOR NO KEY UPDATE (NOT plain FOR UPDATE: that blocks orders' foreign-key checks and can deadlock against an order holding ticket-type locks; piece 3 and covers lock it the same way), then every order of the event FOR UPDATE (all statuses, not just pending: pay locks the order row first, so a pay in flight either finishes first and leaves a paid order you void and refund, or waits and gets 409), then its ticket types through events.LockTicketTypes(ctx, tx, eventID, ttIDs); void every ticket that is not already void
(checked-in included); for every voided ticket that was paid for, refund it: refund ledger entries (through piece 6's
exported function) and an order.refunded webhook per order, with order statuses updated (refunded /
partially_refunded per the refund rules); cancel every pending order with your own org-scoped UPDATE (orders.MarkCancelled only matches the buyer's own order) (status cancelled, holds dropped, NO waitlist promotion: the event is dead); clear the waitlist; set status cancelled; emit event.cancelled last. Works on drafts
and on events that already started. Cancelling twice = 409 event_cancelled. Comp tickets (CSV import) are voided but
not refunded (no order, no payment). After cancel, the ledger summary invariant must still hold: refunded_cents
includes every ticket price voided here. Test it with a mix of paid, pending, refunded, checked-in and comp tickets.
