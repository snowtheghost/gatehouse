# Piece 9: check-in and attendee list. Domain folder: internal/checkin ONLY (check-in AND the attendee list both live there; internal/attendees belongs to piece 10's CSV work, do not touch it).
Branch p9-checkin. Compose project jr-p9, port 18109. Read common.md first.
Spec: "Check-in" and "Attendees" under "API: check-in, attendees, CSV and cover images", plus the Permissions table.
Routes: POST /api/orgs/{orgId}/events/{eventId}/check-in {code}; GET /api/orgs/{orgId}/events/{eventId}/attendees
(paginated tickets with holder and status, ?q=). Owner and staff only.
Must get right: valid ticket of THIS event becomes checked_in with checked_in_at; second check-in 409
already_checked_in; two scanners at the same moment, exactly one 200 (single conditional UPDATE ... WHERE status =
'valid' RETURNING, then classify the miss); void ticket 409 ticket_void; unknown code or another event's ticket 404
(scope the lookup by event AND org in SQL). Emit ticket.checked_in through the platform emit helper inside the same
transaction (no ticket code in the payload). ?q= is a case-insensitive substring of holder name or email with % and _
matched LITERALLY (escape them, use ESCAPE in ILIKE). Attendee list must meet p95 < 500 ms on an event with
thousands of tickets: index (event, seq) and keep the page query simple. Tickets must exist to test this: create
them in tests directly through the store or wait for orders on main; if orders are not merged yet, seed comp tickets
with a test-only helper that lives in the e2e package via the API you have (or SQL through docker exec on jr-p9 db).
