# Security map

Where each control lives, so a reviewer can go straight to the code instead of inferring it. Written by Wren from reading the merged code, not from the briefs. State as of 1:43 PM on 5 December; it is updated as pieces land. `docs/THREATS.md` is the list every change is held against, and the `T` numbers below refer to it.

Rule for the whole codebase (`CLAUDE.md`, rule 16): every SQL value goes through a query parameter, and any line that looks unsafe but is not carries a comment saying why.

## Who can touch what

| Control | Where | How |
|---|---|---|
| Error order 401, 404, 403, 400, 409, the same on every route | `internal/platform/httpx/pipeline.go`, `Org`, `Authed`, `Public` | Every route is registered through one of these three wrappers. `Org` authenticates, then looks up the org and the caller's membership (one 404 for "no such org" and "not a member"), then loads the path objects through loaders scoped to that org, then checks the role, and only then runs the handler that reads the body |
| Tenant isolation (T2) | every `store_pg.go` | Queries on tenant data take the org id as a bound parameter in the `WHERE` clause: for example `EventInOrg` and `UpdateTicketType` in `internal/events/store_pg.go`, `CheckIn` in `internal/checkin/store_pg.go`, every query in `internal/webhooks/store_pg.go`. An object named under the wrong org is not found; nothing is fetched first and checked afterwards |
| Events hidden by teams are 404 (Addendum A rules 4, 7, 8; T21, T22, T23) | `internal/events/service.go`, `EventForCaller`, `EventForScope`; `OrgEvents` in `internal/events/store_pg.go` | Every org route that takes an event or something inside it (detail, PATCH, publish, cancel, ticket types, cover upload, check-in, the attendee list, CSV import and export) loads the event through `EventForCaller` in the pipeline's load step. It reads the caller's `teams.Scope` (T1's one shared scope) and answers the same 404 as an unknown id when the scope does not cover the event, before any role or body check. The org event list applies the same scope in SQL, `($4 OR e.team_id IS NULL OR e.team_id = ANY($5))` with both values bound. Public routes never use it (rule 9, T28) |
| Who sets and moves an event's team (T26) | `internal/events/domain.go`, `CheckCreateTeam`, `CheckMove`; `internal/events/service.go`, `Create`, `Patch` | A `team_id` must be a team of the org: 404 through `teams.Service.Team`, and the `(team_id, org_id)` foreign key on every write. Create needs a team the caller covers (403, D13). A change needs the owner, or the lead of both the current and the new team, checked against the locked event row with the scope read in the same transaction (403, D14). A team deleted during the write fails the foreign key and answers 404, never 500 |
| The two ticket routes are the current holder's only (Addendum B; T36, D31) | `internal/orders/transfer_store_pg.go`, `TicketHeldBy`, `LockTicketHeldBy`; `internal/orders/transfer_service.go`, `HeldTicket`, `Transfer` | `GET /api/tickets/{id}` and the transfer find the ticket only `WHERE t.id = $1 AND lower(t.holder_email) = lower($2)`, the caller's email bound. Anyone else, the buyer once it has moved on and the org's owners and staff included, gets the same 404 as an unknown id, before the body is read. The transfer checks it again on the row it locks |
| Last owner | `internal/orgs/service.go`, `checkOwnerRemains` | Locks the org's owner rows, then the target row, always in that order, and applies the rule to the locked rows |

## Accounts and sessions

| Control | Where | How |
|---|---|---|
| Password storage | `internal/identity/password.go` | argon2id, 19 MiB, 2 passes, 16 byte random salt, compared in constant time |
| Session tokens | `internal/platform/ids/ids.go` `Token`; `internal/identity/service.go` `HashToken`; table `sessions` | 32 bytes from `crypto/rand`. Only the SHA-256 is stored. Each row has `expires_at` (24 hours) and `revoked_at` (logout) |
| Login does not reveal which emails exist (T8) | `internal/identity/service.go`, `Login` | An unknown email is verified against a dummy hash, so it costs the same work and returns the same body |
| Password hashing cannot exhaust the server | `internal/identity/password.go`, `AcquireHashSlot` | At most 2 hashes per CPU run at once, and the slot is taken before any database connection, so a burst of logins queues without holding connections |
| Login rate limit (T11) | `internal/identity/service.go`, `Login`; `MaxLoginFailures` in `domain.go` | Failures are counted per email under a per-email lock inside a transaction that commits, so they count even when the request fails. Decision D5 fixes the boundary |
| User objects carry no secrets (T16) | `internal/identity/domain.go` | The response type has only id, email, name and created_at |
| Ids cannot be guessed | `internal/platform/ids/ids.go`, `New`, `TicketCode` | 128 bits from `crypto/rand`, with a type prefix. Ordering uses a separate `seq` column that never leaves the server as an id |

## Money and inventory

| Control | Where | How |
|---|---|---|
| No overselling (T20) | `internal/events/store_pg.go`, `LockTicketTypes`, `AddCounters`; migration `0001_p1_schema.sql`, `ticket_types_no_oversell` | Counters change only under `FOR UPDATE` on the ticket type row, the lock query is scoped to the event (`AND t.event_id = $2`) so a ticket type id from another event locks nothing, rows are locked in ascending id order, and `CHECK (sold + held <= quantity)` is the last line of defence |
| Append-only ledger (T3) | migration `0001_p1_schema.sql`, `ledger_no_update_delete`, `ledger_no_truncate` | Database triggers reject every update, delete and truncate |
| Idempotency keys | `internal/platform/idem/idem.go`, `Begin`, `Save` | The key is claimed with a unique insert inside the caller's transaction; a different request under the same key is `409 idempotency_conflict`; a failed request rolls its key back |
| A transfer races check-in, refund and other transfers with exactly one winner (T30) | `internal/orders/transfer_service.go`, `Transfer`; `transfer_store_pg.go`, `ShareTransferEvent`, `LockTicketHeldBy`, `MoveTicket`; migration `0008_b4_transfers.sql` | One transaction: the event row `FOR SHARE`, then the ticket row `FOR UPDATE` (the row check-in and refunds lock; the same event-first order as creates, refunds and event cancel). The holder is re-checked on the locked row (another transfer that won makes this one 404), then the rules run on it, then a conditional update (`status = 'valid' AND transfer_count < 3`) sets the holder, a new code and the count. The old code then matches no ticket, so a check-in that waited on the lock gets 404. `CHECK (transfer_count BETWEEN 0 AND 3)` is the last line of defence |
| Check-in happens once | `internal/checkin/store_pg.go`, `CheckIn` | One conditional update scoped to org, event and code, `WHERE status = 'valid'` |

| Paying happens once | `internal/orders/store_pg.go`, `MarkPaid`; `internal/payments/pay.go` | One conditional update moves the order from pending to paid (`status = 'pending' AND expires_at > now()`, scoped to the buyer). Of any number of pays at once, one gets through; tickets, the ledger entry and the webhook row are written in the same transaction |
| Pay and cancel are the buyer's only | `internal/payments/service.go`, `buyerOrder` | 404 unless the caller can see the order, 403 unless they bought it, both before the body is read |
| Card numbers (T10) | `internal/payments/card.go`, `ParseCard` | The full number never leaves the request handler. Only the last four digits are stored, and a declined payment rolls back, so nothing of that card is kept. Checked at 12:18: no full card number in the app logs or in a full database dump after 62 paid orders |
| Secrets at rest and in logs | `internal/auth`, `internal/webhooks`, the request log | Checked at 12:51 on main: a session token, a password, a wrong password, a webhook secret and a ticket code each appear 0 times in the app log and the database log. In a full database dump, tokens and passwords appear 0 times (only hashes are stored). The webhook secret and the ticket code are stored as they are: the app has to sign deliveries with the first and show the ticket holder the second |
| Expired holds | `internal/orders/service.go`, `ExpireDue`; `store_pg.go`, `ClaimExpired` | A worker expires orders past `expires_at` one per transaction with `SKIP LOCKED`; pay and cancel refuse by `expires_at` itself, so a late pay cannot slip in before the worker runs |

| Refunds happen once | `internal/payments/refunds_service.go`, `Refund`; `refunds_store_pg.go` | The order row is locked first, so refunds of one order run one at a time; the idempotency key is claimed in the same transaction; every named ticket is locked and checked before anything changes; each query is scoped to the org and the order |
| Refunds and the ledger are the owner's only | `internal/payments/refunds_http.go` | Both routes go through the org wrapper with the owner-only role: 404 for a non-member or an order of another org, 403 for staff |
| Ledger entries are written in one place | `internal/payments/service.go`, `AppendLedger` | Payments and refunds both append through it, inside the transaction of the action; the database triggers refuse any change to an existing row |
| Ledger summary | `internal/payments/refunds_store_pg.go`, `LedgerSums` | Computed in SQL over the whole org in one statement, scoped to the org by parameter. Its `fees_cents` and `tax_cents` (Addendum B, D28) come from the tickets of the same events, under the same org and lead filter, in that same statement |
| Tax per ticket, in whole cents (Addendum B, T34) | `internal/orders/domain.go`, `PriceTicket`, `NewOrder` | Every ticket is priced once, when its order is created, in int64 only: `((price_paid + fee) * bps + 5000) / 10000`, halves up, never on the order total and never with floats. The prices are captured on the order's items and copied onto the tickets at payment, so a later change to a price, a fee or a tax rate never touches an existing order. An order is free (paid at once) only when its total is 0 |
| A refund keeps the fee, an event cancel returns it (Addendum B, T32) | `internal/payments/refunds.go`, `RefundFor`, `FeesKept`, `FeesReturned`; `refunds_service.go`, `refundTickets` | The refund route passes `FeesKept` (price paid + tax per ticket) and event cancel's `RefundAllTickets` passes `FeesReturned` (price paid + fee + tax): named at each call, never guessed. Each void ticket stores its `refunded_cents` in the same update that voids it, and the refund's amount and its ledger entry are their sum |
| Promo codes: max_redemptions and once per user, under concurrency (Addendum B, T31) | `internal/promos/service.go`, `Claim`, `Record`, `Release`, `ReleasePending`; `store_pg.go`, `Lock`; migration `0006_b2_promo.sql`, `promo_redemptions_pkey`, `promo_codes_event_id_code_key` | A code's redemptions are rows of `promo_redemptions`, inserted and deleted only while its `promo_codes` row is held `FOR UPDATE`, and that lock is always taken after the ticket type locks (order create, expiry, buyer cancel, event cancel). The count and the user's row are read in statements AFTER the lock, so they see the redemption the previous holder just committed (a count inside the locking statement would read the snapshot from before the wait: seen to let 19 of 50 orders through a limit of 10). The primary key (promo_id, user_id) refuses a second redemption by one user; the unique index (event_id, code) on the upper-cased code makes `promo_code_taken` with no check-then-insert race. Refunds never touch redemptions. A replay with the same idempotency key returns the stored response before any of this runs |
| Promo codes: existence cannot be probed (T35), hidden events stay hidden (T36) | `internal/promos/domain.go`, `ErrInvalid`, `CheckUsable`; `internal/promos/http.go`, `Register` | A missing, inactive, out-of-window or non-applying code are one error with one message. The three promo routes load the event through `EventForCaller`, so staff in teams get 404 for events they do not cover, before any 403 or 400; every promo query carries the org id |

| Event cancel | `internal/events/cancel_service.go`, `cancel`; `cancel_http.go` | Owner only through the org wrapper. One transaction, with locks in one fixed order: the event, then every order of it, then every ticket type (ascending id), and only then the refunds. Each query is scoped to the org and the event. Raced against imports, pays, order cancels, refunds, check-ins and new orders at 12:43: no server error, ledger net zero, every seat back |
| Deadlocks never become a 500 | `internal/platform/db/db.go`, `InTx`, `InTxOnce` | Locks are taken in one fixed order everywhere. As a net under that, `InTx` runs a transaction again when Postgres aborts it with a deadlock (40P01) or a serialization failure (40001), three tries at most. Anything that sends over the network inside its transaction uses `InTxOnce`: today that is only the webhook sender, so one pass never sends twice |
| Teams (addendum A): one rule for who covers and who leads | `internal/teams/domain.go`, `Scope`; `service.go`, `ScopeFor`, `lockForMembers`; `store_pg.go` | One per-request `Scope` answers "which events does this member cover, and which do they lead", and every other domain asks it; nothing computes coverage another way. Owners cover and lead everything, staff in no team cover everything and lead nothing, staff in teams cover the subtrees of their teams plus events with no team. Every team query carries the org id, and the foreign keys carry it too, so the database itself refuses a team of another org as a parent, a membership's team or an event's team. Creating and moving teams take a per-org tree lock, so two moves cannot make a cycle or pass the depth limit. Member changes lock the user's org membership row, so two leads cannot both remove someone's last two teams |
| Teams: a hidden event is 404 everywhere | `internal/events/service.go`, `EventForCaller`, `EventForScope`; `internal/orders/service.go`, `OrderVisibleTo`; `internal/orders/store_pg.go`, `OrgOrders` | One loader sits in front of every org route that takes an event (detail, patch, publish, cancel, ticket types, cover, check-in, attendees, import, export), so an event the caller does not cover is the same 404 as an unknown id, before any 403 or 400. Someone else's order for a hidden event is 404 too. Lists are filtered in the SQL, so a page never reads a hidden row. A buyer's own orders and the public routes never go through the scope |
| Teams: what a lead may do with money | `internal/payments/refunds_service.go`, `mayRefund`, `mayRefundLocked`; `refunds_store_pg.go`, `LockMemberRole`, `ledgerFrom`; `internal/events/service.go`, `ShareEvent` | A refund is 404 when the caller cannot see the event, then 403 when they see it but do not lead it. The lead check runs again inside the refund's transaction (`mayRefundLocked`), and that is the check that counts: the caller's membership row is locked FOR SHARE, then the event row FOR SHARE (before the order row: event then orders, as in event cancel), and the scope is read again and checked against the locked row. A lead removed, or the event moved to another team, at the same moment either waits for the refund or is seen by it (403 or 404). FOR SHARE and not FOR KEY SHARE, because a move takes FOR NO KEY UPDATE, which key share does not block. The ledger page and its summary share one SQL fragment, so a lead's summary can never cover more than the entries they see |
| Teams: a lead's webhooks | `internal/webhooks/domain.go`, `Manager`; `store_pg.go`, `SubscribedIDs` | A lead sees, deletes and reads deliveries of only the webhooks they created; anyone else's is 404. Who receives an event is decided when it fires, inside the same transaction: the query walks up from the event's team to the root and keeps webhooks whose creator is a lead on that path. An event with no team reaches only owners' webhooks, and a former lead's webhook matches nothing |

## Input and output

| Control | Where | How |
|---|---|---|
| Malformed input never becomes a 500 (T18) | `internal/platform/httpx/middleware.go`, `guardInput`, `recoverPanics`; `decode.go`, `DecodeJSON` | NUL bytes and invalid UTF-8 in the path or query are refused before any handler; JSON bodies are capped at 1 MB, must be a single value and may not carry unknown fields; a panic becomes a JSON 500 and the process keeps running |
| Pagination cursors (T6) | `internal/platform/httpx/pagination.go` | The row sequence number is sealed with AES-256-GCM under a random nonce, with the list's path as additional data. A cursor reveals nothing, and one the server did not issue, or one issued for another list, is refused with 400. The key is derived with HKDF from a secret kept in the database, so cursors survive a restart |
| Search cannot be used as a wildcard | `internal/checkin/domain.go`, `SearchPattern` | `%`, `_` and backslash in `?q=` are escaped and the query uses `ILIKE ... ESCAPE` |
| CSV export is safe in a spreadsheet (T5) | `internal/attendees/domain.go`, `Defuse` | Every cell that starts with `=`, `+`, `-`, `@`, tab or carriage return gets a leading quote |
| CSV import limits | `internal/attendees/domain.go`, `ParseImport` | 1 MB and 1,000 data rows, checked before rows are processed |
| Cover uploads (T9, T13) | `internal/media/domain.go`, `Detect`; `internal/media/http.go` | Type comes from the first bytes only, never the filename or the declared type; exact 5 MB cap; the body must be multipart with a `file` field (D7); served with the detected type and `X-Content-Type-Options: nosniff` |
| Ticket codes never leave in webhooks (T17) | `internal/webhooks/domain.go`, `StripCodes` | Every `code` field is removed from a payload at any depth |
| After a transfer only the new holder, and the org's owners and staff, see the new code (T29; D32, D33, D34) | `internal/orders/transfer.go`, `BuyerView`, `WithoutCode`, `HeldBy`; `internal/orders/service.go`, `Get`, `BuyerOrders`; `transfer_service.go`, `Transfer` | Each transfer issues a new code from `ids.TicketCode`. The buyer's own order views (`GET /api/orders/{id}`, `GET /api/me/orders`) go through `BuyerView`, which drops the `code` key from every ticket the buyer does not hold: a code is hidden unless the holder is the viewer, never the other way round. The transfer's own response and its `ticket.transferred` webhook carry the ticket without its code (and `StripCodes` still applies) |
| Logs | `internal/platform/httpx/middleware.go`, `logRequests` | Method, path, status and duration. No bodies, no headers, no query strings |

## Webhooks (T1)

| Control | Where | How |
|---|---|---|
| Private addresses are refused at registration and at delivery | `internal/webhooks/domain.go`, `BlockedAddr`, `BlockedName`; `internal/webhooks/guard.go`, `CheckRegistration`, `DialContext` | Loopback, private, link-local, metadata, carrier NAT and the IPv6 forms that embed an IPv4 address are blocked. A host is refused if any address it resolves to is blocked |
| DNS that changes between check and connect | `internal/webhooks/guard.go`, `DialContext` | Delivery connects to the address that was checked, by IP, never by name again |
| Allowed hosts | `internal/webhooks/domain.go`, `Allowed` | Exact match, ignoring case, against `WEBHOOK_ALLOWED_HOSTS` |
| Redirects and proxies | `internal/webhooks/guard.go`, `NewHTTPSender` | Redirects are never followed and count as failures; no proxy is used; 5 second timeout |
| Secrets | `internal/webhooks/domain.go` | The secret is returned once at creation and is excluded from every other response |
| Signature | `internal/webhooks/domain.go`, `Sign` | HMAC-SHA256 of `timestamp + "." + body` |

## Container

| Control | Where | How |
|---|---|---|
| Image | `Dockerfile` | Built from scratch, runs as user 65532, no shell |
| Database | `docker-compose.yml` | Not published to the host; only the app can reach it. Memory limits on both services |

## SQL that is concatenated, and why it is safe

A search for string-built SQL finds four places. None of them puts a request value into the text.

- `internal/events/store_pg.go`: `eventCols` and `ttCols` are constant column lists.
- `internal/orgs/store_pg.go`: `memberSelect` is a constant.
- `internal/checkin/store_pg.go`, `Attendees`: the optional search clause is a constant fragment; the pattern itself is parameter `$5`.
- `internal/platform/db/db.go`: runs the migration files embedded in the binary.

## Known limits

- Request headers over 1 MiB in total are answered by Go's HTTP server with a plain-text 431 before our code runs, so that one response is not in the spec's error format (measured at 11:59 with a 1.2 MB header). Headers below that reach our handlers: a 100 KB `Authorization` header gets the JSON 401.
- A header value that holds a DEL character (0x7f) is refused by Go's HTTP server before our code runs, with a plain-text 400 (measured at 12:04: 30 of 30). The status is right; the body is not in the spec's error format, and because the server closes without reading the body, a client can see a connection reset instead. We left this alone: fixing it means replacing the server's request parser.
- The login rate limit is per email, as the spec defines it. There is no limit per client address.
- `docker-compose.yml` carries a default database password so that `docker compose up` works with no setup. The database is not reachable from outside the compose network. Set `POSTGRES_PASSWORD` to override it.

## What was tested from outside

`hidden-tests/` is a black-box suite written from the spec by someone who did not read the code first; `test_10_hostile.py` and `test_11_tenant.py` exist only to break the app. `harness/probes/` holds the attack scripts Airy runs against every deploy. `LIVE.md` has the current measured result of both.
