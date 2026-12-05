# Piece 7: waitlist. Domain folder: internal/waitlist. Branch p7-waitlist. Compose project jr-p7, port 18107.
Read common.md first. Depends on piece 4 merged (and works with piece 1's release()).
Spec: "Waitlist" in full. Routes: POST/DELETE /api/events/{eventId}/ticket-types/{ttId}/waitlist,
GET .../waitlist/me -> {position} or 404.
Must get right: published event that hasn't started (unpublished/unknown 404, started 409 sales_closed); ticket
type remaining must be 0 (409 not_sold_out); joining twice 409 already_on_waitlist (unique index); positions start
at 1, first come first served, computed as the count of earlier entries (seq) + 1 so leaving/promotion moves everyone
up; leaving when not on it 404. Promotion is piece 1's release(): verify end to end that cancel, expiry and refund
each promote the first in line with a pending 1-ticket order holding ORDER_HOLD_SECONDS (paid if price 0), remove them,
and emit waitlist.promoted; one person per released unit; a promoted order that expires or is cancelled promotes
the next; released units reach public sale only when the waitlist is empty. If release() is wrong, fix it in
internal/platform (or wherever piece 1 put it) and say so in the PR. Concurrency: 30 users joining at once get
distinct positions 1..30.
