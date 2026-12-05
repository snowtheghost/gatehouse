# Piece 1: base and contract (Junior's brief, Gatehouse, Harness Hackathon 5 Dec 2026)

You are building piece 1 of Gatehouse, the API in SPEC.md (next to this file; the repo also has it as docs/SPEC.md).
Read SPEC.md in full first, then the repo's CLAUDE.md and LIVE.md. The spec text is the contract: exact paths, status
codes, error codes, field names. Every later piece (2 to 13) builds on what you write here, in parallel, by other
agents, so the shared helpers and the layout matter more than anything else. Aim to open the PR within about 40 minutes.

## Where and how
- Repo: the gatehouse clone you are started in. Work on branch `p1-base`. Commit in small steps. Push the branch and
  open ONE PR with `/Users/Junior/.local/bin/gh pr create` (account snowtheghost). NEVER push to main, never merge.
- Go: `/Users/Junior/.local/bin/go` (1.27). Set `go 1.25` in go.mod (the Docker build uses golang:1.25).
- This Mac has NO Docker. The Docker host is nest-02, reached ONLY as:
  `sudo -n -u airy ssh -o BatchMode=yes airy@192.168.3.128 '<cmd>'`
  Ship the tree: `tar -C . --exclude .git -czf - . | sudo -n -u airy ssh -o BatchMode=yes airy@192.168.3.128 'rm -rf ~/jr-build/p1 && mkdir -p ~/jr-build/p1 && tar -xzf - -C ~/jr-build/p1'`
  Run it: `... 'cd ~/jr-build/p1 && GATEHOUSE_PORT=18101 docker compose -p jr-p1 up -d --build --wait'`
  Test from here: `GATEHOUSE_URL=http://192.168.3.128:18101 /Users/Junior/.local/bin/go test ./...`
  Reset: `... 'cd ~/jr-build/p1 && docker compose -p jr-p1 down -v'`. Tear down with that when you finish.
  nest-02 runs ~50 family containers and Wren's deploy of main on port 18080: touch ONLY compose project jr-p1 and port 18101.
- Stack (decided): Go, standard library net/http (1.22 method patterns), pgx/v5 with pgxpool, Postgres 17
  (postgres:17-alpine), golang.org/x/crypto/argon2. Keep dependencies minimal.

## Architecture (Dad 10:42: monolith, clean architecture, YAGNI, DDD, SOLID; Wren 10:43)
One Go module, one binary. Layout:
- `cmd/gatehouse/main.go`: wiring only (config from env, pool, migrations, router, workers).
- `internal/<domain>/` for each domain: identity, orgs, events, orders, payments (incl. ledger), waitlist, checkin,
  attendees, media, webhooks. Inside each domain package, files by layer:
  `domain.go` (entities, value objects, rules: NO SQL, NO HTTP), `service.go` (use cases: open a transaction, call the
  rules, call the store), `store.go` (a small interface the service needs) + `store_pg.go` (its Postgres
  implementation), `http.go` (thin handlers: decode, call the service, encode; plus a `Register(mux, deps)` func).
- `internal/platform/` for the shared plumbing: db (pool, tx helper, migrations), httpx (errors, decode, pipeline,
  pagination, auth middleware, recovery, logging), ids, clock/time formatting, config.
- Dependencies point inward only: http -> service -> domain; store_pg implements the service's interface. Handlers
  never touch SQL. Domains call each other only through the other domain's service (e.g. orders calls waitlist's
  release through an interface), never its store.
- Every store method that touches an org-owned table takes `orgID` as a REQUIRED argument and filters by it in the
  SQL (Mom 10:43). No optional tenant filters.
- YAGNI: build only what the spec asks. No frameworks, no ORM, no generic repositories, no interfaces without a
  second user except the store boundary. Later pieces fill in their own domain folder and never edit another
  domain's files except to call its service.
- Piece 1 creates every domain folder with its `Register` stub so the other twelve agents work in separate folders.

## Security first (host's briefing, 10:31)
Scoring deducts 8 points for every critical: anyone outside an org changing something inside it. 4 for a high: the same
with a little inside knowledge (for example a guessed or leaked ID). So every query that touches an org's data must be
scoped by the org AND the caller's membership in the same SQL, never by an ID from the path alone. Mom's threat list is
in the repo as docs/THREATS.md once Wren adds it: read it and follow it.

## What piece 1 delivers
1. docker-compose.yml: services `app` and `db`. App published as `"${GATEHOUSE_PORT:-8080}:8080"` (default 8080 is the
   spec; the variable lets us run copies side by side). Postgres NOT published. Named volume for data (persists across
   `restart`, wiped by `down -v`). Env defaults exactly: ORDER_HOLD_SECONDS=600, WEBHOOK_RETRY_BASE_SECONDS=2,
   WEBHOOK_ALLOWED_HOSTS= (empty). DB password via env with a default in compose (no secrets in code). Healthchecks on
   both (app: a `healthcheck` subcommand of the binary, no curl needed), app depends_on db healthy, resource limits on
   both services (app 2 CPUs/1 GB, db 2 CPUs/2 GB). `docker compose up` alone must start everything; health 200 well
   under 60 s.
2. Dockerfile: multi-stage, golang:1.25 build, small runtime image, non-root user. Import `time/tzdata` so IANA zones
   work in any image.
3. Migrations run at startup (embedded SQL, applied in order, recorded in a table). FULL schema for every entity in
   the spec now, so later pieces add columns rarely. Later pieces add files named `NNNN_pX_<what>.sql` with their piece
   number to avoid clashes. Include: users (unique lower(email)), sessions (sha256 of token, expires_at, revoked),
   orgs (unique slug), memberships, events (timezone, starts/ends UTC and local text, status, cover bytes + mime),
   ticket_types (quantity, max_per_order default 10, sales_start/end, AND counters `sold` and `held` kept on the row),
   orders (status, total_cents, expires_at, card_last4, user, event), order_items, tickets (code unique, holder_email,
   holder_name, status, checked_in_at, order nullable for comps, price_cents), waitlist (unique ticket_type+user,
   created_at), ledger (append-only: a trigger that rejects UPDATE and DELETE), webhooks, webhook_events (the outbox:
   one row per event per subscribed webhook, unique per (event id, webhook id)), webhook_deliveries (attempts),
   idempotency_keys (user, scope, key, request hash, status code, response body, created_at; unique user+scope+key),
   login_failures or equivalent. Every table gets an internal `seq bigserial` for stable oldest-first ordering; seq is
   never exposed.
4. Shared helpers in their own package(s), each with unit tests:
   - IDs: opaque random (>=128 bits, e.g. prefix + base32). Ticket codes >=128 bits random.
   - Errors: one writer for `{"error":{"code","message"}}` with the spec's codes; panic recovery middleware that
     returns 500 JSON without crashing; a request pipeline helper that applies the spec's order 401, 404, 403, 400,
     409: authenticate first, then load the org and membership (non-member = 404 not_found), then role (403
     forbidden), THEN decode and validate the body (400), then state (409). Body decoding happens after authz.
   - JSON decode: reject malformed JSON, wrong types and unknown fields with 400 validation_error; body cap 1 MB by
     default (413 payload_too_large), overridable per route (covers and CSV will raise it). Never 500 on bad input.
   - Time: format every timestamp as UTC `2006-01-02T15:04:05.000Z`.
   - Pagination: `?limit=` default 50, over 100 becomes 100, under 1 or non-numeric is 400; `?cursor=` is opaque and
     HMAC-signed over seq with an app secret (generated randomly once and stored in the DB on first boot, so it
     survives restarts); a cursor we didn't issue is 400. Returns `{"items":[...],"next_cursor": string|null}`,
     oldest first. Make it a generic helper later pieces call with their query.
   - Auth middleware: `Authorization: Bearer <token>`; missing, invalid, expired (24 h) or logged-out token is 401
     unauthenticated.
   - Authz helpers: requireMember(org) (404 if not a member, also 404 for an unknown org), requireRole(owner|staff).
   - Scoped loaders (Mom, 10:41): ONE function per object kind that takes the caller and returns the object or
     404, so no handler ever checks ownership by hand: eventInOrg(orgID, eventID), ticketTypeInEvent(eventID, ttID),
     orderInOrg(orgID, orderID) (order's event belongs to the org), orderVisibleTo(caller, orderID) (buyer, or a
     member of the event's org; anyone else 404), webhookInOrg(orgID, webhookID), ticketInOrder(orderID, ticketID).
     Each is one SQL query that joins up to the org. For routes with no org in the path, the object's own org decides
     membership. Later pieces must use these and nothing else.
   - lockTicketTypes(tx, ids): SELECT ... FOR UPDATE in ascending id order, always, so orders never deadlock.
   - Idempotency helper for orders and refunds: inside the caller's transaction, insert the key row (user, scope, key,
     hash of the canonical request); a concurrent duplicate waits on the unique index and then reads the stored
     response; same key + same hash returns the stored status and body; different hash is 409 idempotency_conflict;
     a failed request rolls back so the key is not used up. Key: 1 to 255 printable ASCII, else 400.
   - emit(tx, orgID, eventType, data): writes one outbox row per webhook of that org subscribed to the type, inside the
     caller's transaction, with a stable event id. It strips any `code` field from data, recursively (ticket codes
     must never leave in webhooks). Piece 12 only delivers from the outbox.
   - release(tx, ticketTypeID, units): the ONLY way inventory comes back. Caller holds the ticket type lock. For each
     unit: if the waitlist has someone, take the first (oldest), remove them, create a pending order of 1 unit for them
     holding it for ORDER_HOLD_SECONDS (or paid with a ticket issued if the price is 0, no ledger entry), and emit
     `waitlist.promoted`; otherwise lower the held/sold counter. Document the exact counter rules in code comments.
5. Routes: each domain's `http.go` registers its own routes through `Register`; `main.go` calls every domain's
   Register once. Unknown routes return 404 JSON. The shared helpers in 4 live in `internal/platform/` (scoped loaders
   live in the domain that owns the object and are exported through its service). Auth (6) is the identity domain.
6. Implement now: `GET /api/health` (200 `{"status":"ok"}` only once the DB is migrated and reachable),
   `POST /api/auth/register`, `POST /api/auth/login`, `POST /api/auth/logout`, `GET /api/me`, exactly per the spec:
   argon2id with a random salt; password 10 to 1,024 characters (count characters, not bytes); email trimmed, stored
   as given, unique and compared case-insensitively, 409 email_taken on register; login failure is 401 with ONE
   message whether or not the email exists, and takes the same time (hash against a dummy when the user is unknown);
   more than 10 failed logins for one email within 60 s returns 429 rate_limited for that email until the window
   passes, even with the right password (count failures in a sliding 60 s window; the 11th attempt gets 429); tokens
   are 32 random bytes, only their sha256 stored, 24 h expiry, logout revokes. User objects are
   `{id, email, name, created_at}`, never hashes or tokens. Sensible length caps on every string (400 beyond them).
7. Logging: one line per request with method, path, status, duration. Never log bodies, tokens, passwords or card
   numbers.
8. Tests: unit tests for the helpers, and black-box e2e tests in Go (package e2e, skipped unless GATEHOUSE_URL is set)
   against the running app, covering health, register, login, logout, me, every 400/401/409/429 rule above, and
   malformed bodies (bad JSON, wrong types, unknown fields, a 2 MB string) never giving 500. Each test uses unique
   random emails so tests run in parallel on one database. `scripts/test.sh` runs `go test ./...` with
   GATEHOUSE_URL defaulting to http://localhost:8080 (CI runs it after `docker compose up`).

## Definition of done
`docker compose -p jr-p1 up -d --build --wait` is healthy on nest-02, `go test ./...` passes against it (paste the
output in the PR), `go vet ./...` clean, gofmt clean. PR title "P1 base: compose, schema, helpers, auth". PR body:
the spec lines this covers (quoted), what each shared helper is for and how later pieces must call it, how to run
the tests, and a "Decisions" list of every judgment call where the spec was silent (Wren copies it into
DECISIONS.md). Do not write README.md, HARNESS.md, DECISIONS.md or LIVE.md: Wren owns docs. Do not merge.
Then reply with: PR URL, what is in it, anything you could not do.
