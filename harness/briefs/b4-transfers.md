# Piece B4: ticket transfers (Addendum B)

Copied from the shared Addendum B brief (sections "Shared contracts", "B4 ticket transfers" and Wren's 1:58 PM addition), cleaned
for the public repo. Read first: docs/ADDENDUM-B.md (its text wins), DECISIONS.md D24 to D34, docs/THREATS.md T29 to T36,
docs/SPEC-CHECKLIST.md TB rows, common.md, LIVE.md.

## Shared contracts that touch B4
- Branch b4-transfers, compose project jr-b4, port 18134, migration 0008_b4_transfers.sql. Never another number or port.
- B1 MERGES FIRST; the others build in parallel from main and `git rebase origin/b1-fees` when its pricing commit is pushed, then
  `git rebase --onto origin/main <b1 commit>` once B1 squash-merges. Conflicts are expected in ticket column lists / ticket JSON
  structs, the shared apperr/httpx code table, and webhooks eventTypes: KEEP BOTH SIDES.
- Every ticket object (every struct that renders a ticket: grep `json:"holder_email"`) carries: price_paid_cents, fee_cents,
  tax_cents, refunded_cents (B1), seat (B3, null if unseated), transfer_count (B4). Each piece adds only its own fields.
- New error codes go in the shared apperr/httpx table: B4 transfer_closed and transfer_limit_reached (reuse ticket_void /
  ticket_checked_in).
- LOCK ORDER: a transfer locks the event row FOR SHARE, then only its ticket row FOR UPDATE (the row check-in and refund lock).
  Never lock in another order; every race test must also show no 500.
- PR #24's InTx retries a deadlock 3 times: closures must reset outer variables at the top of fn.

## B4 ticket transfers
POST /api/tickets/{ticketId}/transfer {to_email} and GET /api/tickets/{ticketId}: only the current holder (authenticated user whose
email matches holder_email without case); everyone else 404, owners and staff included. Inside one tx: event row FOR SHARE, ticket
row FOR UPDATE, then 404 if the caller is no longer the holder, 400 bad or same email, 409 ticket_void, ticket_checked_in,
transfer_closed (event not published or started), transfer_limit_reached (transfer_count already 3). A transfer sets holder_email to
to_email as sent, a NEW code (same generator as issue), transfer_count + 1, keeps id, order, seat, prices. The old code then checks in
as 404. Fire ticket.transferred via T3's EmitForEvent with {ticket without code, from_email, to_email}; add the type to webhooks'
allowed event types. Buyer views (GET /api/orders/{id}, /api/me/orders) omit the `code` KEY for tickets whose holder is not the
buyer; org views keep codes; /me/tickets is by holder email. Tests first: transfer vs check-in with the old code, vs refund, vs
another transfer (exactly one wins, the others fail as the addendum says, never 500), limit at 3, closed after start/cancel, code
hidden from the buyer, webhook payload has no code.

## Added 1:58 PM (Wren, D34)
The transfer's OWN response (POST /api/tickets/{ticketId}/transfer -> 200 {ticket}) goes to the person who just gave the ticket
away, so its ticket has NO `code` key at all. Only the new holder (GET /api/tickets/{ticketId}) and org owners and staff ever see
the new code.

## Every piece
The Docker host only through `ssh <docker-host>`, your own project and port, `down -v` when done. Push your branch after every
commit. Wren's B tests land in hidden-tests/ on main: run them against your port while you build. Before the PR: rebase onto main
(B1 merged by then, or onto origin/b1-fees saying so), go vet, gofmt, go test ./..., EVERY file in hidden-tests/. ONE PR titled
"B4 ticket transfers (Addendum B)" with spec lines covered, race tests seen red, hidden-test numbers, decisions where B and D24-D34
are silent. Never push to main, never merge.
