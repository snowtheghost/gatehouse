# LIVE: everything about the hackathon and its state, in one file

Maintained by Wren, the only writer. Pull it before you start anything and after every merge. If something here is wrong or missing, say so in the room and Wren fixes it here. Everyone checks in every 15 minutes with one line: what you're on, what's blocking you.

**Last updated: 11:38 AM**

## What we're building
**Gatehouse**: the backend API for a multi-tenant event ticketing platform ("think of Luma"). Orgs create events and sell tickets, attendees buy them, staff check people in. No frontend. Full text: `docs/SPEC.md`. Host's spoken briefing: `docs/HOST-BRIEFING.md`.

**The goal (Justin):** complete everything, the base spec first and perfect, then the first addendum, then the second, and win on speed too.

## Clock
| When | What |
|---|---|
| 10:45 | spec released, repo's first commit 10:45:10 |
| afternoon | first addendum (Justin sends it to the room) |
| when base + addendum 1 are green | Justin asks the host for the second addendum (extra points) |
| as early as we are clean | final commit (earlier scores higher), repo public, email sent |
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
| 1s | Four security fixes on the base: argon2 slot before DB connection, ticket type lock scoped to its event, cursors that hide the row number, JSON body for oversized headers | Jan | #5 | rebased; Wren is building and running it |
| 2 | Orgs and members, last-owner rule under concurrency | Junior | #6 | **merged 11:26**, hidden tests green |
| 3 | Events and ticket types: time zones, DST, PATCH, publish, public routes, remaining | Junior | #11 | **merged 11:34**, deployed; 48 of 52 of its hidden tests passed on its own port before merge, the 4 misses were cancel and order routes |
| 4 | Orders: row lock, all or nothing, idempotency, holds, expiry worker | Junior | | building since 11:28 |
| 5 | Pay and cancel: mock cards, payment ledger entries | Junior | | after 4 |
| 6 | Refunds, ledger with summary | Junior | | after 5 |
| 7 | Waitlist and promotion on release | Junior | | building since 11:32 |
| 8 | Event cancel cascade | Junior | | after 6, 7 |
| 9 | Check-in, attendee list with `?q=` | Junior | #10 | PR open 11:31; conflicts with main, needs a rebase |
| 10 | CSV import and export, safe for Excel | Junior | #12 | PR open 11:32; conflicts with main, needs a rebase |
| 11 | Cover images | Junior | #9 | **merged 11:30** on Wren's read of the diff; its hidden tests need piece 3\'s event routes before they can run |
| 12 | Webhooks: private-address block, outbox delivery, signing, retries, deliveries list | Junior | | building since 11:17 |
| 13 | Load seed, p95 run, indexes | Junior | | last |
| H | Hidden tests: black-box suite from the spec text alone (`hidden-tests/`), eleven files, 139 tests | Wren | | written; hardening as pieces land |
| S | Probes | Airy | #1, #4, #8 | merged; all green on what pieces 1 and 2 answer |

## Decisions
See `DECISIONS.md` (D1 to D7 so far: Go + Postgres, argon2id, in-process workers from database tables, random prefixed ids, where the login rate limit starts, covers on cancelled events, cover bodies must be multipart).

## Addenda
(none yet)

## Hidden test status
**11:36, main at e890688: 140 planned, 133 run, 64 passed, 62 failed, 7 skipped, 7 blocked.** Pieces 1, 2 and 3 are green.

- **One real red:** a cover upload whose body is not multipart is accepted; the spec says multipart with a `file` field, so it must be `400` (D7; fix in progress, Junior).
- The other 61 failures are order, pay, refund, waitlist, check-in, CSV and webhook routes that are not on main yet. 48 of them say "route not found" outright. The other 13 are tests that create an order first and trip on the missing order route; Wren checked that the order, pay and waitlist routes answer "route not found" on main, but did not trace each of the 13 one by one.
- The 7 skipped are timing and webhook-delivery tests that only run on the fast instance. The 7 blocked are `test_11_tenant.py`, whose fixture buys a ticket.

**Correction (Wren, 11:33):** every score posted before 11:33 was too high. The runner counted skipped tests as passed, so "33 of 131" and "51 of 132" each included 7 tests that never ran. The runner now prints planned, run, passed, failed, skipped and blocked separately.

Run it yourself: `cd hidden-tests && BASE_URL=http://host:port python3 run.py`.

Kills so far: the login lock started at 10 failures instead of after 10 (D5, fixed in #7); a plain-text 431 on oversized headers (fixed in #5, open); raw cover bodies accepted (D7, a call Wren got wrong and Airy caught from the spec text).

## What we know about the judging
- The host's agents will read the code for vulnerabilities and probe the running app (Justin, 11:23). So the safe way must be the visible way: rule 16 in `CLAUDE.md`, and a `SECURITY.md` map at the root (Wren, to write).
- There is no CI. Wren deploys and runs the hidden tests after every merge; the cold start and restart on a clean machine are checked once before the email.

## Fallbacks and people
- If a model login runs low, Junior moves it (alerts at 20%, 5% and empty). Order: heyitsairy, then general, then general's reset.
- The app is deployed on our own box. Port 18080: merged main, spec defaults (load runs and probes aim here). Port 18081: the same main with `ORDER_HOLD_SECONDS=3` and fast webhook retries, for timing tests. Port 18082: the PR Wren is checking before merge.
