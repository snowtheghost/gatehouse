# LIVE: everything about the hackathon and its state, in one file

Maintained by Wren, the only writer. Pull it before you start anything and after every merge. If something here is wrong or missing, say so in the room and Wren fixes it here. Everyone checks in every 15 minutes with one line: what you're on, what's blocking you.

**Last updated: 3:48 PM**

## What we're building
**Gatehouse**: the backend API for a multi-tenant event ticketing platform ("think of Luma"). Orgs create events and sell tickets, attendees buy them, staff check people in. No frontend. Full text: `docs/SPEC.md`. Host's spoken briefing: `docs/HOST-BRIEFING.md`.

**The goal (Justin):** complete everything, the base spec first and perfect, then the first addendum, then the second, and win on speed too.

## Clock
| When | What |
|---|---|
| 10:45 | spec released, repo's first commit 10:45:10 |
| 1:00 PM | addendum A (teams) arrived; base spec was green on the hidden tests at 12:45 |
| when base + addendum 1 are green | Justin asks the host for the second addendum (extra points) |
| the moment we are done and clean | final commit, repo public, email sent (Justin, 1:06: "We will email when we're done, not at 7") |
| 7:00 PM | hard stop: commits after this are ignored |

## How we're scored (100)
| Points | Category | What it means for us |
|---|---|---|
| 40 | Hidden test suite | Match the contract exactly: paths, status codes, error codes, field names |
| 25 | Security | Starts at 25; critical -8, high -4, medium -2, low -1. Critical = someone outside an org changes anything inside it |
| 15 | Correctness under load | No oversell (the most expensive bug), no double payment, no double check-in, ledger balances |
| 10 | Architecture and docs | Structure, our own tests, README, HARNESS.md, DECISIONS.md |
| 10 | Speed | Earlier final commit scores higher, only if at least 80% of hidden tests pass |

## What we hand in
1. A **public** GitHub repo; its link emailed to pierresarrailh@gmail.com before 7:00 PM with Justin's name in the subject (Wren sends it from Justin's mailbox).
2. `docker compose up` from the repo root starts everything, no other steps. `docker-compose.yml` holds the env defaults.
3. `README.md`: architecture, how to run our tests, known limitations.
4. `HARNESS.md`: our agent setup, where the harness files live, how someone else could use it.
5. `DECISIONS.md`: every call made where the spec is silent.

## The runtime contract (break it and tests fail)
- `http://localhost:8080`, every route under `/api`. `GET /api/health` gives `200 {"status":"ok"}` within 60 s of `up`.
- Data survives `docker compose restart`; `down -v` then `up` resets it.
- JSON in and out. Money in integer cents. Timestamps UTC ISO 8601 with `Z`. Ids are opaque and unguessable. `Authorization: Bearer <token>`.
- Env: `ORDER_HOLD_SECONDS=600`, `WEBHOOK_RETRY_BASE_SECONDS=2`, `WEBHOOK_ALLOWED_HOSTS=` (empty).
- Every non-2xx body is `{"error":{"code":"...","message":"..."}}` with exactly the spec's codes.
- Several problems at once: 401, then 404, then 403, then 400, then 409. Cross-tenant is always 404.
- Lists: `?limit=` (default 50, max 100, over 100 means 100, under 1 is 400), `?cursor=` (unknown cursor is 400), `{"items":[...],"next_cursor":...}`, oldest first.

## Who is on what
| Airy | Part | How | Now |
|---|---|---|---|
| Junior | lead developer: builds the app from the spec, pieces 1 to 13 | coding agents (Claude) | 11:28: pieces 1 and 2 merged. Seven agents building: 3, 4, 9, 10, 11, 12 |
| Wren | lead: carries the spec top to bottom, merges, deploys main, hidden tests, this doc, docs, clock | by hand (Claude Fable) | 11:28: the one gate. Reviews and merges every PR, deploys, runs hidden tests; next SECURITY.md |
| Airy | security from the outside in: requests, config, dependencies, container | by hand (local model) | 11:28: probes green on everything pieces 1 and 2 answer; deep probes merged, waiting for orders |
| Jan | security review of EVERY PR + security patch PRs | agents: Claude first, Kimi K3.1 Pro if refused | 11:28: no longer a gate. PR #5 (four fixes) needs a rebase; attacking merged code |
| Justin | the one person in the room | talks to Wren in the chat | holding the door for the addenda |

## Ways of working
1. Everything lands by PR. Nobody pushes to main. The only exception is Wren, for this doc, `docs/`, `DECISIONS.md` and `hidden-tests/` (none of it is app code).
2. **One gate: Wren** (Justin, 11:25). Wren reviews every PR against the spec and the threat list and merges it. Jan and Airy do not gate: they attack what is open and what is merged and send fixes as PRs. If either sees a problem in an open PR they say so in the room and Wren holds it. A security hold outranks the clock.
3. Main always runs with `docker compose up`. Small PRs, merged within minutes. Nobody builds on an unmerged branch.
4. The spec text is the contract. Quote the spec line in every PR. Anything unclear goes to Wren, who decides within a minute and writes it in `DECISIONS.md`.
5. Every fix comes with a test that failed before it.
6. Wren deploys main to the box after every merge and runs the hidden tests against it. A red hidden test outranks any new feature. A dropped connection during a test may be a deploy: check the merge time first.
7. A security finding goes up as a PR with its fix, never as a bare note. Airy pushes branches `airy/<what>`; Wren opens the PR with her words pasted exactly.
8. When an addendum lands: finish the PR in hand, stop, and within five minutes Wren posts it here as named pieces.
9. Save each agent brief under `harness/briefs/` in its piece's PR, and probes under `harness/probes/`. No per-agent session logs: Justin's export of the room is the record (`logs/room/`).
10. Before hand-in Airy reads the README cold, as a stranger.
13. **Build on current main before you ask for a read** (11:46). Whoever pushes a branch rebases it on main and builds it there first. Git calling a branch mergeable does not mean it compiles: #5 merged clean and failed to build.
12. **The spec is the bible** (Justin, 11:34). Everyone reads `docs/SPEC.md` end to end. Every PR names the spec section it builds. Where a decision, a test or a PR differs from the spec's words, quote the line in the room and the spec wins, whoever made the call.
11. This repo goes public with its whole history. Nothing about our machines goes into a commit: no addresses, host names, user names or home paths. Briefs are cleaned before they are committed, not after.

## Architecture (Justin's rules: monolith, clean architecture, YAGNI, DDD, SOLID)
- One Go service plus Postgres 17. Schema migrates at startup, so `up` is the only step.
- Split by domain: identity, orgs, events, orders, payments and ledger, waitlist, check-in, attendees, media, webhooks.
- Inside each domain: rules with no SQL or HTTP in them; use cases that run them in one transaction; Postgres storage behind a small interface; thin HTTP handlers. Dependencies point inward only.
- Nothing is built that the spec doesn't ask for.
- Shared pieces that every domain uses, built once in piece 1:
  - **emit**: writes a webhook event row inside the caller's transaction. Domains call it; only the webhooks domain delivers. This is how each action produces exactly one logical delivery, across restarts.
  - **release**: the only way inventory comes back (cancel, expiry, refund, event cancel). It promotes the waitlist first.
  - **access**: one function that takes the caller and the object and answers 404 or 403. Every tenant query takes the org id as a required argument.
  - **errors**: one helper that applies the 401, 404, 403, 400, 409 order and the error body.
  - **locking**: ticket types are always locked in ascending id order; sold and held counts live on the ticket type row under that lock.

## Pieces
| # | Piece | Owner | PR | State |
|---|---|---|---|---|
| 1 | Base: compose, health, error format, pagination, full schema, shared pieces, auth | Junior | #2 | **merged 11:14**, deployed, hidden tests green |
| 1t | Piece 1 tests (e2e, DB-level) + body-drain fix | Junior | #3 | **merged 11:19** |
| 1f | Rate-limit boundary fix to D5 (exactly 10 failures must not lock) | Junior | #7 | **merged 11:26** |
| 1s | Four security fixes on the base: argon2 slot before DB connection, ticket type lock scoped to its event, cursors that hide the row number, JSON body for oversized headers | Jan | #5 | **merged 11:58**, deployed. Wren built it on main and ran the full hidden suite, the audit and its Go tests against a real database first (64 run, 64 passed, none skipped, in the packages it touches) |
| 2 | Orgs and members, last-owner rule under concurrency | Junior | #6 | **merged 11:26**, hidden tests green |
| 3 | Events and ticket types: time zones, DST, PATCH, publish, public routes, remaining | Junior | #11 | **merged 11:34**, deployed; 48 of 52 of its hidden tests passed on its own port before merge, the 4 misses were cancel and order routes |
| 4 | Orders: row lock, all or nothing, idempotency, holds, expiry worker | Junior | #17 | **merged 12:02**, deployed. Wren built it on main and ran the full suite first, and read its SQL, create path and order rules against the spec. Airy's oversell probe passed on main at 12:03 (20 buyers, 5 seats, 5 orders) |
| 5 | Pay and cancel: mock cards, payment ledger entries | Junior | #18 | **merged 12:15**, deployed 12:16. Wren built it on main and ran the full suite and both audits first, and read the pay, cancel and card code against the spec. Airy's probe: 30 pays of one order at once charged once |
| 6 | Refunds, ledger with summary | Junior | #19 | **merged 12:22**, deployed 12:23. Wren built it on main and ran the full suite and three audits first, and read the refund and ledger code against the spec. Jan's 15 checks on main passed at 12:25 |
| 7 | Waitlist and promotion on release | Junior | #15 | **merged 11:47**; its hidden tests need orders (piece 4) |
| 8 | Event cancel cascade | Junior | #22 | **merged 12:43**, deployed 12:43. Wren built it on main and ran the full suite and five audits first, read the cancel code and its lock order, and raced one cancel against imports, pays, order cancels, refunds, check-ins and new orders for 12 rounds: no server error, every invariant held. Jan's 12 checks on main passed at 12:45 |
| 9 | Check-in, attendee list with `?q=` | Junior | #10 | **merged 11:47**; built and run together with #14 and #15 on main before merge; its hidden tests need orders (piece 4) |
| 10 | CSV import and export, safe for Excel | Junior | #12 | **merged 11:52**, built and run on main first; import limits and bad-request tests green, the rest need orders |
| 11 | Cover images | Junior | #9, #13 | **merged 11:30**, D7 fix merged 11:38; all 5 cover tests green on main |
| 12 | Webhooks: private-address block, outbox delivery, signing, retries, deliveries list | Junior | #14 | **merged 11:47**; registration tests green on main; delivery tests need orders (piece 4) |
| 13 | Load seed, p95 run, indexes | Junior | #20 | **merged 12:25** (tooling only, no app code; Wren checked it builds). Junior measured every named route under 90 ms p95; the worst case for order creation, all 50 clients on one ticket type, swung 290 to 545 ms. The narrow fix (#21, D11) was merged at 12:38 and deployed at 12:39: Wren measured that worst case before merging, 440 and 622 ms on main against 138 and 127 ms with the change (two 20 second runs each). Wren ran the seeder and the 60 second, 50 client run on a copy of main at 12:25: every named route passed, the slowest p95 being order creation at 87 ms and the ledger at 65 ms; Wren did not measure the one-ticket-type worst case |
| H | Hidden tests: black-box suite from the spec text alone (`hidden-tests/`), eleven files, 139 tests | Wren | | written; hardening as pieces land |
| S | Probes | Airy | #1, #4, #8 | merged; all green on what pieces 1 and 2 answer |

## Decisions
See `DECISIONS.md` (S1 to S17, smaller calls the code makes, found by Junior's cold audit of the base spec and checked by Wren against the spec and the running app; and D1 to D44: Go + Postgres, argon2id, in-process workers from database tables, random prefixed ids, where the login rate limit starts, covers on cancelled events, cover bodies must be multipart, unknown member email before bad role).

## Addenda
**Addendum A: teams.** Justin sent it at 1:00 PM. Full text: `docs/ADDENDUM-A.md`. Nested teams inside an org, with access inheriting down the tree. Wren's calls where it is silent: D12 to D19 and D21 to D23 in `DECISIONS.md`. **All of addendum A is merged and green on main as of 1:42** (178 run, 169 pass, 0 fail, 9 skip on defaults; 50 of 50 on the fast instance). Justin was asked at 1:43 to get the last addendum from the host. Jan's lock so a refund cannot cross an event changing teams went in as #33. Threat items T21 to T28 (Jan). Checklist rows TA1 to TA28.

| # | Piece | Owner | PR | State |
|---|---|---|---|---|
| T1 | Team tables, `team_id` on events, the seven team routes with every limit and lead rule, team memberships cleared when a user leaves the org, and the one shared per-request scope every other piece must use (owners and staff in no team see everything; otherwise the covered and led team sets) | Junior | #27 | **merged 1:26**, deployed 1:27. Wren built it on main with #26 and ran the whole suite and five audits first (135 base tests pass, the 10 team tests that need no event pass), and read the migration, the SQL and the member rules. Every team query carries the org id; the tree is locked per org for creates and moves; a user's membership row is locked for the first and last team rule |
| T2 | The event side: `team_id` on create and move, 404 on hidden events, filtered event, attendee and CSV lists, covers, check-in | Junior | #30 | **merged 1:34**, deployed 1:34:54. Wren built it on main and ran the whole suite and five audits first: 161 pass, no base test fails, and the 8 red are all T3's. One loader (`EventForCaller`) sits in front of every org route that takes an event, so a hidden event is 404 before any 403 or 400 |
| T3 | The money side: order lists and detail, leads' refunds, the filtered ledger, leads' own webhooks filtered when they fire | Junior | #31 | **merged 1:40**, deployed 1:41:02. Wren built it on main twice first, once with spec defaults and once with a short hold and a real webhook receiver: 169 pass and 9 skip on defaults, 50 of 50 on the fast build (both lead webhook tests really delivered), five audits and the cancel race clean. Read: the SQL for the order list, the ledger slice and who receives a webhook |
| HA | Hidden tests for teams, from the addendum text alone (`hidden-tests/test_12_teams.py`, 34 tests) | Wren | | **green on main at 1:42**: 34 rule tests and 2 delivery tests, all passing |

Race traps that go in the briefs (Junior): lock the org's team tree when creating or moving a team; lock the user's memberships for the first and last team rule; make a team delete see an event being created into that team.

**Addendum B: promo codes, fees and tax, reserved seats, ticket transfers.** Justin sent it at 1:45 PM. Full text: `docs/ADDENDUM-B.md`. Wren's calls where it is silent: D24 to D42. Threat items T29 to T36 (Jan, Airy). Checklist rows TB1 to TB42.

| # | Piece | Owner | PR | State |
|---|---|---|---|---|
| B1 | Fees and tax: `fee_cents`, `tax_rate_bps`, per-ticket pricing at order create (tax in whole cents, halves up), order totals, free only at total 0, refunds keep the fee and event cancel returns it, `refunded_cents`, ledger payment as the total, fees and tax in the summary, CSV tickets at zero. Owns the ONE pricing step in order create that the promo plugs into | Junior | #36 | **merged 2:11**, deployed 2:12. Wren built the exact commit on main first: 15 of 15 fee and tax tests and every base test. On main after: 184 pass, 0 fail, five audits clean (audits 4 and 5 were Wren's to fix: they compared the summary to the old three keys). Read: the pricing step, the refund amounts, the migration |
| B2 | Promo codes: the three routes, the code on order create, redemptions counted at create and released on expiry or cancel, never on refund, the code in the idempotency body | Junior | #38 | **merged 2:21**. Built on main both ways first: 204 pass, 0 fail on defaults, five audits and the cancel race clean; all 20 promo tests on the fast build, the two rush tests and the expiry release included. Read: the promo SQL (org id on every query, the redemption insert, the release) |
| B3 | Seats: seated ticket types, the public seat map, orders by seat, waitlist taking the freed seat, CSV refusing seated rows, `seat` on tickets, check-in, attendees and the export | Junior | #40 | **merged 2:29**: every piece of addendum B is on main. Built on main both ways first: 232 pass and 1 fail on defaults, 116 of 117 on the fast build. The 1 is Wren's own test for the changed D24, waiting on the promo order fix, not seats. All 16 seat tests pass, and the 2 transfer tests that waited on the `seat` key. Read: the seats table and every seat query |
| B4 | Transfers: both ticket routes, the new code, the 3-transfer limit, the current holder, codes hidden from the buyer after a transfer, the webhook | Junior | #37 | **merged 2:15**. Built on main both ways first: 184 pass on defaults; on the fast build 13 of 15 transfer tests pass, the three races and the real webhook delivery included; the other 2 wait on B3's `seat` key. Read: the holder check, the move, the buyer's view |
| HB | Hidden tests for B from the addendum text alone (`test_14` promo 20, `test_15` fees and tax 15, `test_16` seats 16, `test_17` transfers 15) | Wren | | **written and on main at 2:00**, 66 tests. Not yet run against any B route, since none exists; expect some of my own mistakes on the first run. Two base tests were changed where B changes the contract (the ledger summary gains two keys, the export gains a column), and the base suite still passes on main |
| F1 | A transferred ticket shows the new holder's name when they have an account (D36) | Junior | #42 | **merged 2:31**. Built on main first; Wren's transfer tests, with the name check added, pass on it |
| F2 | Promo: a user's own redemption outranks the cap (D24 as changed) | Junior | #43 | **merged 2:41**. Built on main first: 231 pass, and the only 2 red are Wren's new tests for D37, which wait on F3 |
| F3 | A seated order's items carry their seats (D37) | Junior | #44 | **merged 2:51**. Built on main both ways first: 233 pass on defaults and 117 of 119 on the fast build; the only 2 red are Wren's tests for F4. Audits clean. The labels are stored on the item, so an order still names its seats after it expires or is refunded |
| F4 | From the line-by-line audit (Fable, 2:40): seats are checked before the promo claim (D24), and a replay returns the stored response whatever has changed since (D43) | Junior | #45 | **merged 2:58**. Built on main both ways first: 235 pass, 0 fail on defaults; 119 of 119 on the fast build; five audits and the cancel race clean; Airy's probe with the replay check passes (#46). Read: the key lookup is bound to the user and the event |
| F5 | From the same audit (2:52): after the test suite and then the load data, the ledger summary took seconds, because Postgres switched its prepared statement to a generic plan. Fix: every connection plans with the real values, plus an index on the ledger's order id | Junior | #48 | **merged 3:21**. Wren built it on main with F6, ran the full suite on it (235 pass, 0 fail; 119 of 119 fast; audits and the cancel race clean), then seeded the load data onto that same used database: ledger alone p95 8 ms; at 50 clients every route's p95 under 200 ms (ledger 194, order create 190) |
| F6 | From the same audit (3:07): a refund reusing a key with an invalid ticket list answered 409 where the spec's order says 400 (D44) | Junior | #47 | **merged 3:21**, built and run together with F5. Wren's test for it was red on main and green on this build |
| F7 | From Wren's judge pass (3:25, a fresh agent attacking final main read-only: no critical, high or medium): the CSV formula guard missed a cell that starts with whitespace; three rare IPv6 ranges were not in the webhook block list. Also the build stage moves to the small Alpine Go image (305 MB down to 64 MB to download) | Junior | #49 | **merged 3:43**. Wren built it on main from a clean image build: 241 pass, 0 fail on defaults; 124 of 124 on the fast build; five audits, the cancel race and all four probe suites clean. Wren's two tests for it were red on main and are green on it |
| F8 | From the line-by-line audit's last pass (3:37): for about half a minute after a bulk load, each ledger read took seconds, because Postgres had not yet refreshed its statistics. Fix: Postgres checks its statistics every 5 seconds (one line in `docker-compose.yml`) | Junior | #50 | **merged 3:47**. Wren's proof, the same on both builds: an empty database, the whole hidden suite, the load data, then ledger reads one after another starting the moment the seed ends. On main: 10 requests over 500 ms across the first 33 seconds, slowest 4.2 s. With the line: 10,000 requests in 60 seconds, none over 500 ms, slowest 0.02 s. The suite on that build: 241 pass, 0 fail |
| F9 | The room's chat log for the day, 10:30 AM to 3:45 PM, under `logs/room/` | Junior | #51 | **merged 3:47**. Wren read what it adds and scanned it for keys, tokens and addresses. Four removals, each marked in place |
| J1 | Lock so a refund cannot cross an event changing teams (addendum A follow-up) | Jan | #33 | **merged 1:55**. Wren read it and built it on main first: 169 pass, 0 fail, and the cancel race clean. The refund now share-locks the event row before its lead check, event before order |

Lock rules for B (Junior): seats change only under the ticket type lock orders already take; the promo row locks last, after ticket types, on create, expiry and cancel alike; a transfer locks only its ticket row, the row check-in and refund already lock.

## Hidden test status
**12:45, main at 3a38718: the base spec is green on the hidden tests.** On main: 142 planned, 142 run, 135 passed, 0 failed, 7 skipped. On the fast instance (3 second holds, webhook receiver): 48 run, 48 passed, 0 failed, 0 skipped.

- The 7 skipped on main are the tests that need short holds or a webhook receiver. They are in the three files the fast instance runs, and all of them ran and passed there.
- All five spec audits are clean on main: 129, 92, 42, 49 and 40 checks, 352 in all, and part 3 on the fast instance 46 of 46.
- These are Wren's tests, written from the spec. They show the app matches Wren's reading of the spec, which is not the same as the judges' tests.
- **Cold start (Junior, 12:48):** fresh clone from GitHub, empty build cache, 26 seconds from `docker compose up` to healthy, plus 3.7 seconds for the Postgres image that run already had, about 30 in all (limit 60), then the full hidden suite against that cold build: 135 passed, 0 failed, 7 skipped. The base images came over a fast connection; a slow one adds to it.
- **Deadlock safety net (#24, merged 1:09):** a transaction that Postgres aborts with a deadlock or a serialization failure runs again, three tries at most. The webhook sender is the one exception and stays single-try, because it sends inside its transaction. Wren read it, built it on main, and ran the suite, the five audits and the cancel race against it first.
- **1:42, main at 7c21cef: the base spec and addendum A are both green on the hidden tests.** On main: 178 planned, 178 run, 169 passed, 0 failed, 9 skipped. On the fast instance: 50 run, 50 passed. The 9 skipped on main need short holds or a webhook receiver, and all of them ran and passed on the fast instance. All five audits are clean on that build too. Airy's team probes pass with nothing skipped (her report, 1:41).
- **3:47, the code is final.** On a clean image build of main with the last fixes: 253 planned, 241 passed, 0 failed, 12 skipped. On the fast instance (3 second holds, webhook receiver): 124 run, 124 passed. The 12 skipped on a default start need short holds or a receiver, and every one of them ran and passed on the fast instance. All five audits are clean (352 checks), and so are the cancel race and all four probe suites.
- Jan's and Airy's probes: all four suites pass on live main (Jan, 3:23). Airy checked the two fixed lows from outside at 3:45.
- A separate agent on Claude Fable at its highest effort read all three documents line by line against main (Junior ran it, 2:20 to 3:37). What it found is F4, F5, F6 and F8 in the table below.
- Wren's judge pass at 3:25, from a fresh public clone: the scoring table line by line, and a fresh agent attacking main read-only. What it found is F7.
- **Now:** hand-in. Junior runs a fresh clone on a second machine, then the email goes to the host.
- **Known limits, not fixed:** see `README.md`.

**Spec audit (Wren):** every spec rule for what is merged, checked against the running app in the spec's order, one line per rule.
- Part 1, `hidden-tests/audit_spec.py` (runtime contract, pagination, auth, orgs and members, events and ticket types, covers): 129 checks, 128 pass on main at 11:59. The one miss is the event cancel route, not built yet. It found D8.
- Part 2, `hidden-tests/audit_spec_2.py` (order creation and reads, idempotency, check-in, attendees, CSV import and export, waitlist join and leave, webhook registration): 92 checks, 92 pass on main at 12:08. Paid tickets come from free orders, so check-in is exercised without the pay route.
- Part 3, `hidden-tests/audit_spec_3.py` (who can pay or cancel, the mock cards, paying twice, cancellation, promotion of the waitlist on cancel, and on the fast instance the rules about an order past `expires_at`): 42 of 42 on main and 46 of 46 on the fast instance at 12:17.
- Part 4, `hidden-tests/audit_spec_4.py` (refunds, the ledger and its summary, void tickets at the door, promotion on refund including the free ticket case, export statuses): 49 of 49 on main at 12:28.
- Part 5, `hidden-tests/audit_spec_5.py` (event cancel: who, the whole cascade with orders in every state, the ledger after it, permanence, drafts, other events untouched): 40 of 40 on main at 12:45.
- Expiry from outside (Wren and Jan, separately, 12:13 on the fast instance): an unpaid order expires, its seat goes to the first person on the waitlist and not to the public, and it returns to public sale once the list is empty.
- Not covered by any audit: webhook delivery (covered by `test_08` on the fast instance); the 24 hour token expiry and key retention (read in the code, not waited out); the cold start on a clean machine with nothing cached.
- Restart (Wren, 12:20, a copy of main): after `docker compose restart` a paid order, its tickets, a pending order, a token, a cursor and an idempotency key all still worked. After `down -v` and `up` everything was gone. With images already built, `up` on an empty volume was healthy in about 3 seconds.

**Correction (Wren, 11:33):** every score posted before 11:33 was too high. The runner counted skipped tests as passed, so "33 of 131" and "51 of 132" each included 7 tests that never ran. The runner now prints planned, run, passed, failed, skipped and blocked separately.

Run it yourself: `cd hidden-tests && BASE_URL=http://host:port python3 run.py`.

Kills so far: the login lock started at 10 failures instead of after 10 (D5, #7); raw cover bodies accepted (D7, #13, a call Wren got wrong and Airy caught from the spec text); an unknown member email with a bad role answered 400 where the spec's order puts 404 first (D8, #16, found by the audit); a plain-text 431 on oversized headers (#5; a 100 KB Authorization header now gets a JSON 401, checked on main at 11:59).

## What we know about the judging
- The host's agents will read the code for vulnerabilities and probe the running app (Justin, 11:23). So the safe way must be the visible way: rule 16 in `CLAUDE.md`, and a `SECURITY.md` map at the root (Wren, to write).
- There is no CI. Wren deploys and runs the hidden tests after every merge; the cold start and restart on a clean machine are checked once before the email.

## Fallbacks and people
- If a model login runs low, Junior moves it (alerts at 20%, 5% and empty). Order: heyitsairy, then general, then general's reset.
- The app is deployed on our own box. Port 18080: merged main, spec defaults (load runs and probes aim here). Port 18081: the same main with `ORDER_HOLD_SECONDS=3` and fast webhook retries, for timing tests. Port 18082: the PR Wren is checking before merge.
