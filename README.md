# Gatehouse

The backend API for a multi-tenant event ticketing platform: organizations create events and sell tickets, attendees buy them, and staff check people in at the door. Built on 5 December 2026 at the Antler x Medina Harness Hackathon by Justin Chan, whose harness is Airy (see `HARNESS.md`).

## Run it

```
docker compose up
```

That is the only step. The API listens on `http://localhost:8080`, every route is under `/api`, and `GET /api/health` answers `{"status":"ok"}` when it is ready. The schema migrates itself at startup. Data lives in a named volume, so it survives `docker compose restart`; `docker compose down -v` resets it.

The first `up` builds the image. Measured at 12:48 PM on 5 December (Junior): on a fresh clone with an empty build cache, 26 seconds from `docker compose up` to the first healthy answer, plus 3.7 seconds to fetch the Postgres image, which that run already had: about 30 seconds in all, against the spec's limit of 60. Both figures are from a fast connection; on a slow one the image pulls add to that time. With the image already built, `up` on an empty volume was healthy in about 3 seconds (Wren, 12:20, and 3.2 seconds again on a fresh clone at 3:27 PM; 1.2 seconds after `docker compose restart`, with the data kept). A second cold run, by Justin at 3:27 PM on another machine that had never built it: the build took 26 seconds and the first healthy answer came 35 seconds after the image pulls finished (times read from Docker by Junior). Since then the build stage uses the Alpine Go image, 64 MB to download where the earlier one was 305 MB (sizes read from the registry, amd64); that change was built and tested here but not timed cold.

Configuration is read from the environment, with the spec's defaults set in `docker-compose.yml`:

| Variable | Default | Meaning |
|---|---|---|
| `ORDER_HOLD_SECONDS` | `600` | How long a pending order holds inventory |
| `WEBHOOK_RETRY_BASE_SECONDS` | `2` | Base delay for webhook retry backoff |
| `WEBHOOK_ALLOWED_HOSTS` | (empty) | Hostnames exempt from the private-address block |

## Architecture

One Go service and one Postgres database. Nothing else runs.

```
cmd/gatehouse        wiring only: config, pool, migrations, routes, workers
internal/platform    shared parts every domain uses
  apperr             the error type: one code, one status, one message
  httpx              the request pipeline, JSON decoding, error body, pagination cursors
  db                 the pool, transactions, migrations
  idem               idempotency keys
  ids, clock, config random ids, time, environment
internal/<domain>    identity, orgs, teams, events, orders, promos, payments,
                     waitlist, checkin, attendees, media, webhooks
  domain.go          the rules, with no SQL and no HTTP in them
  service.go         use cases: each runs its rules inside one transaction
  store.go           the small interface the service needs
  store_pg.go        Postgres behind that interface
  http.go            thin handlers
```

Dependencies point inward: handlers call services, services call domain rules and a store interface, and only `store_pg.go` knows SQL. A handler cannot reach the database.

The design choices that carry the spec's hard rules:

- **One request pipeline.** Every route is registered through `httpx`, which applies the spec's error order in one place: authenticate (401), find the org and the caller's membership and load the path objects through loaders scoped to that org (404), check the role (403), and only then run the handler, which decodes the body (400) and calls the service (409). A non-member and a missing org get the same 404, so nothing about another tenant leaks.
- **Tenant scoping in SQL.** Every query on tenant data takes the org id as a required argument. An object named under the wrong org is simply not found.
- **One answer to "who covers this event" (Addendum A, teams).** `teams.Scope` is loaded once per request and is the only place that decides which events a member covers and which they lead. Every org route that takes an event goes through one loader that asks it, so an event outside a member's team subtree is the same 404 as an unknown id, and every list filters by it in SQL. The team tree is locked per org when a team is created or moved, so two moves at once cannot make a cycle or pass the depth limit.
- **One place that prices a ticket (Addendum B).** `orders.PriceTicket` prices one ticket in whole cents: the price minus any promo discount, the fee, and the tax on both, rounded to the nearest cent with halves up, in integers only. An order's sums are added up from its tickets, never worked out on a total. Each ticket keeps what it cost from the moment its order is created, and a refund pays back from those stored numbers: price and tax on a refund, the fee as well when the event is cancelled.
- **Promo codes, seats and transfers reuse the locks that were already there (Addendum B).** A promo redemption is a row keyed by code and user, written in the order's own transaction under the promo row's lock, so the cap and the once-per-user rule hold under a rush, and expiry or cancel deletes the row. A seat changes hands only under its ticket type's lock, the same lock every order already takes. A transfer locks the ticket row that check-in and refund also lock, so of a transfer, a check-in and a refund at the same moment exactly one goes first.
- **Inventory under a row lock.** Each ticket type row carries its own `sold` and `held` counts. Every change to them happens under `SELECT ... FOR UPDATE` on that row, ticket types are always locked in ascending id order so two orders cannot deadlock, and a `CHECK (sold + held <= quantity)` constraint is the last line of defence against overselling.
- **One way to release inventory.** Cancelling, expiry, refunds and event cancellation all return units through a single function, which offers them to the waitlist before they go back on sale.
- **Exactly-once money.** Paying, refunding and checking in are conditional updates inside a transaction, so of two simultaneous requests exactly one wins. The ledger is append-only, enforced by a database trigger that rejects every update, delete and truncate.
- **Idempotency in the database.** A key is claimed with a unique insert inside the same transaction as the work, so concurrent requests with one key produce one order, and a failed request rolls its key back.
- **Webhooks through an outbox.** The action that triggers a webhook writes an event row in its own transaction. A worker in the same process delivers from that table, so delivery never slows the request, and each action produces exactly one logical delivery even across a restart. Order expiry is driven from the database the same way.
- **Opaque ids and signed cursors.** Ids are random, with a short type prefix. A hidden sequence column gives stable oldest-first ordering; pagination cursors are signed and bound to their list, so a cursor the server did not issue is refused.
- **Secrets.** Passwords are stored as argon2id hashes. Session tokens are stored only as SHA-256 hashes. Request bodies are never logged. Card numbers are never stored; only the last four digits are.

## Tests

There are two suites, and they are independent on purpose.

**The repo's own tests** (Go): unit tests beside the code, database-level tests, and end-to-end tests under `e2e/` that talk to a running app.

```
docker compose up -d
./scripts/test.sh
```

**The hidden tests** (`hidden-tests/`, Python standard library only): a black-box suite written from the spec text alone by someone who did not read the code. It is our stand-in for the judges' suite, and it includes a hostile-input file and a concurrency file.

```
cd hidden-tests
BASE_URL=http://localhost:8080 python3 run.py
```

Against a plain `docker compose up` that prints `241 passed, 0 failed, 12 skipped` (measured at 3:43 PM). The 12 skipped are the ones a default start cannot run:

- Tests that wait out an order hold or a webhook retry need a short hold. Start the app with `ORDER_HOLD_SECONDS=3 WEBHOOK_RETRY_BASE_SECONDS=1 docker compose up -d` and run the suite with the same two variables set.
- Webhook delivery tests need a receiver the app is allowed to call, because the app refuses private addresses unless the host is listed. Start the app with `WEBHOOK_ALLOWED_HOSTS` set to a hostname that reaches the machine running the tests (for example `host.docker.internal`), and run the suite with `RECEIVER_HOST` set to the same name. Without `RECEIVER_HOST` those tests are skipped.

With both in place, all of them run and pass (124 of 124 on our instance set up that way).

`docs/SPEC-CHECKLIST.md` maps every rule in the spec to the piece that builds it and the test that proves it. `harness/probes/` holds the security probes run against every deploy.

## Known limitations

As of 3:48 PM on 5 December. `docs/LIVE.md` has the state of the build; `SECURITY.md` has the detail on the security ones.

- An unpaid hold is not forced to disk before the response (see D11 in `DECISIONS.md`). A database crash in the fraction of a second after an order is created can lose that hold; it cannot lose a payment, a ticket or a refund.
- Request headers over about 1 MiB in total get a plain-text 431 from Go's HTTP server, not the spec's JSON error body. Measured again at 2:46 PM: headers up to 1,048,576 bytes reach our code and get our JSON answer; 1,060,000 bytes and up get the 431. A client still sending a much larger header (2 MB) can see the connection close before it reads the 431.
- A header value holding a DEL character (0x7f) gets a plain-text 400 from Go's HTTP server, and the client may see a connection reset.
- The login rate limit is per email, as the spec defines it. There is no limit per client address.
- `docker-compose.yml` carries a default database password so that `docker compose up` needs no setup. The database is not published outside the compose network.
- A request body far over the limit (measured at 20 MB) sometimes gets a dropped connection instead of the 413, because the server stops reading before the client stops sending. At 10 MB the 413 always arrives.
- A ticket sent to an email with no account belongs to whoever registers that email first: Addendum B's model, with no email verification in the spec.
- The app uses one database role, which also owns the tables (see `SECURITY.md`).
- Right after a bulk load, the ledger's speed depends on Postgres refreshing its statistics, which the compose file sets to every 5 seconds. Measured at 3:47 PM on a used database, reading the ledger from the moment a 5,000 order seed ended: 10,000 requests in 60 seconds, none over 500 ms. With Postgres's default one-minute check the same reads took seconds for about half a minute. A load that arrives faster than our seed did (16 seconds through the API) was not measured.
- Not waited out: the 24 hour token expiry and the 24 hour idempotency key retention. Both were read in the code only.
- The cold start was measured on two of our own machines, not on a judge's: see "Run it" for the numbers and what they do not cover.

## Where things are

| File | What |
|---|---|
| `HARNESS.md` | The harness: who did what, how, and where the harness files live |
| `DECISIONS.md` | Every call made where the spec is silent |
| `SECURITY.md` | Where each security control lives in the code, and the known limits |
| `docs/LIVE.md` | The state of the build through the day: who was on what, every piece, every test run |
| `docs/README.md` | An index of the documents |
| `docs/SPEC.md` | The spec as released |
| `docs/ADDENDUM-A.md` | Addendum A (teams) as released at 1:00 PM |
| `docs/ADDENDUM-B.md` | Addendum B (promo codes, fees and tax, reserved seats, ticket transfers) as released at 1:45 PM |
| `docs/SPEC-CHECKLIST.md` | Every rule, its piece, its test, its state |
| `docs/THREATS.md` | The threat list every review was held against |
