# Spec checklist

Every rule in `docs/SPEC.md`, the piece that builds it, the hidden test file that proves it, and its state. Wren owns this file. A rule is done only when its hidden test is green against deployed main. States: `-` not built, `built` merged but not yet proven, `green` proven, `red` failing.

Hidden test files live in `hidden-tests/` (01 contract, 02 auth, 03 orgs, 04 events, 05 orders, 06 refunds/ledger/waitlist/cancel, 07 check-in/attendees/CSV/covers, 08 webhooks, 09 concurrency).

States (updated 2:32 PM by Wren, from runs against main): `green` means every clause of the rule was checked against the running app and passed; `part` says what was checked and what was not; `-` means not built or not checked yet.

## Runtime contract
| # | Rule | Piece | Test | State |
|---|---|---|---|---|
| C1 | `docker compose up` alone starts everything on `localhost:8080`, routes under `/api` | 1 | deploy | green: fresh clone, empty build cache, `docker compose up` alone, healthy in about 30 s counting the Postgres image fetch, full hidden suite green against it (Junior, 12:48) |
| C2 | `GET /api/health` is `200 {"status":"ok"}` within 60 s | 1 | 01 | green: about 30 s cold including the build and the image fetch (Junior, 12:48); about 3 s with the image built (Wren, 12:20) |
| C3 | Data survives `docker compose restart`; `down -v` resets | 1 | deploy | green: checked 12:20 on a copy of main. After `docker compose restart` a paid order, its tickets, a pending order, a token, a cursor and an idempotency key all still worked; after `down -v` and `up` everything was gone |
| C4 | Env defaults in `docker-compose.yml`: `ORDER_HOLD_SECONDS=600`, `WEBHOOK_RETRY_BASE_SECONDS=2`, `WEBHOOK_ALLOWED_HOSTS=` | 1 | deploy | green |
| C5 | Every non-2xx body is `{"error":{"code","message"}}` with the spec's exact codes; any other 400 is `validation_error` | 1 | all | green |
| C6 | Error precedence 401, 404, 403, 400, 409 | 1 | 01, 03, 05 | green on every route (audits 1 to 5) |
| C7 | Cross-tenant access is always 404 | 1, all | 03, 04, 06, 08 | green on every route (audits 1 to 5, test 03, test 11, Airy's and Jan's probes) |
| C8 | Pagination: default 50, max 100, over 100 treated as 100, under 1 is 400, unknown cursor is 400, `{items,next_cursor}`, oldest first | 1 | 01 | green |
| C9 | Money in integer cents; timestamps UTC ISO 8601 with `Z`; opaque unguessable ids | 1 | 04, 05 | green |
| C10 | Malformed input gives 4xx, never 500 or a crash | 1 | 01 | green |

## Auth, orgs, members
| # | Rule | Piece | Test | State |
|---|---|---|---|---|
| A1 | Register `201 {user, token}`; login `200 {user, token}`; logout `204`; `GET /api/me` `200 {user}` | 1 | 02 | green |
| A2 | Password 10 to 1,024 chars, slow salted hash, never truncated | 1 | 02 | green |
| A3 | Duplicate email `409 email_taken`, case-insensitive | 1 | 02 | green |
| A4 | Login failure `401 unauthenticated`, same message whether the email exists | 1 | 02 | green |
| A5 | Tokens expire after 24 h; a logged-out token is rejected | 1 | 02 | green |
| A6 | More than 10 failed logins per email in 60 s gives `429 rate_limited`, even with the right password | 1 | 02 | green |
| A7 | User objects never include hashes or tokens | 1 | 02 | green |
| O1 | Create org `201 {org}`, creator becomes owner; list my orgs with my `role`; get org | 2 | 03 | green |
| O2 | Slug: lowercase letters, digits, hyphens, 3 to 40, unique (`409 slug_taken`) | 2 | 03 | green |
| O3 | Members list (any member); add, change role, remove (owner only; staff get 403; non-members 404) | 2 | 03 | green |
| O4 | Add needs an existing user (404); already a member is `409 already_member`; PATCH/DELETE of a non-member is 404 | 2 | 03 | green |
| O5 | Always at least one owner: `409 last_owner`, also when two owners demote each other at once | 2 | 03 | green |

## Events and ticket types
| # | Rule | Piece | Test | State |
|---|---|---|---|---|
| E1 | Create event as `draft`; list all statuses; detail `{event, ticket_types}`; PATCH changes only sent fields | 3 | 04 | green |
| E2 | IANA timezone (unknown is 400); local wall-clock in, local and UTC out | 3 | 04 | green |
| E3 | DST gap is `400 invalid_local_time`; DST fold resolves to the earlier time | 3 | 04 | green |
| E4 | `ends_at` after `starts_at`, else 400 | 3 | 04 | green |
| E5 | Publish needs a ticket type (`409 no_ticket_types`); publishing twice is 200 and changes nothing | 3 | 04 | green |
| E6 | A cancelled event refuses edit, publish, cancel, ticket type add or edit with `409 event_cancelled` | 3, 8 | 04 | green (audit 5) |
| E7 | Public list and detail show published events only; `?org={slug}`; unknown slug is an empty list | 3 | 04 | green |
| E8 | Ticket type bounds: price 0 to 100,000,000; quantity 1 to 1,000,000; max_per_order 1 to 1,000, default 10 | 3 | 04 | green |
| E9 | Sales window: optional `sales_start`, `sales_end`; sales always close at event start | 3, 4 | 05 | part: before `sales_start` and after `sales_end` checked; closing at event start not checked |
| E10 | `remaining` = quantity minus sold minus held | 3, 4 | 04, 05 | green |
| E11 | Lowering quantity below sold plus held is `409 quantity_below_sold` | 3 | 04 | green |
| E12 | Owners and staff create, edit, publish; only owners cancel (staff 403); no delete route | 3, 8 | 04 | green |
| E13 | Cancel cascade: void every non-void ticket (checked-in too), refund the paid ones with ledger entries and `order.refunded`, cancel pending orders, clear the waitlist, fire `event.cancelled`; drafts and started events can be cancelled | 8 | 06, 08 | green (audit 5; `event.cancelled` and `order.refunded` delivery by test 08 on the fast instance) |

## Orders and payments
| # | Rule | Piece | Test | State |
|---|---|---|---|---|
| P1 | Create order `201 {order, tickets}` for published events only (else 404) | 4 | 05 | green |
| P2 | All or nothing: `409 sold_out` and nothing held | 4 | 05, 09 | green |
| P3 | Ticket type from another event is `400 validation_error` | 4 | 05 | green |
| P4 | Lines for one ticket type are summed; over `max_per_order` is `400 max_per_order_exceeded` | 4 | 05 | green |
| P5 | Outside the sales window or after start is `409 sales_closed` | 4 | 05 | part: sales window checked; an event that has started not checked |
| P6 | Holds for `ORDER_HOLD_SECONDS`, returns `expires_at` | 4 | 05 | green |
| P7 | A total of 0 is created `paid`, tickets issued, no ledger entry | 4 | 05 | green |
| P8 | `Idempotency-Key` required, 1 to 255 printable ASCII, per user, kept 24 h; same body replays the response; line order and splits don't matter; different body is `409 idempotency_conflict`; a failed request doesn't use the key; concurrent same key makes one order | 4 | 05, 09 | green, except the 24 h retention, which is not tested |
| P9 | Cards: 4242... pays; 4000...0002 is `402 payment_declined` and stays pending; anything else `400 invalid_card` | 5 | 05 | green |
| P10 | Paying a non-pending order is `409 invalid_order_state`; never charge or issue twice | 5 | 05, 09 | green |
| P11 | Never store or log the full card number | 5 | review | green: no response carries the full number (audit 3, Airy); at 12:18 Wren searched the app logs and a full database dump of main (62 paid orders) and of the fast instance for both test card numbers: 0 matches |
| P12 | Payment writes one `payment` ledger entry for the total and one ticket per unit | 5 | 05 | green |
| P13 | Expiry: past `expires_at` becomes `expired`, inventory released; pay or cancel after `expires_at` is `409 invalid_order_state` even if it still shows pending | 4, 5 | 05 (short hold) | green (fast instance, audit 3 and the expiry probes) |
| P14 | Cancel a pending order releases at once; cancelling a non-pending order is `409 invalid_order_state` | 5 | 05 | green |
| P15 | Ticket `code` has at least 128 random bits; `holder_email` defaults to the buyer | 5 | 05 | green |
| P16 | Who sees an order: the buyer, plus owner and staff of the event's org; pay or cancel someone else's is 403 for members, 404 for others | 4, 5 | 05 | green |
| P17 | `GET /api/me/orders`, `GET /api/me/tickets` (by holder email), `GET /api/orgs/{orgId}/orders` | 4, 5 | 05 | green |

## Refunds, ledger, waitlist
| # | Rule | Piece | Test | State |
|---|---|---|---|---|
| R1 | Refund specific tickets of a `paid` or `partially_refunded` order (else `409 invalid_order_state`), owner only | 6 | 06 | green |
| R2 | Refunded tickets become `void`, inventory released; order becomes `refunded` or `partially_refunded` | 6 | 06 | green |
| R3 | Ticket from another order is 400; already void is `409 already_refunded`; checked-in is `409 ticket_checked_in`; any failure refunds nothing | 6 | 06 | green |
| R4 | Refunds are idempotent by key | 6 | 06 | green |
| R5 | Each refund writes one `refund` ledger entry and fires `order.refunded` | 6 | 06, 08 | green (audit 4; `order.refunded` delivered in test 08 on the fast instance) |
| L1 | Ledger: paginated, append-only, `summary {gross_cents, refunded_cents, net_cents}` covering the whole org on every page; owner only | 6 | 06 | green |
| L2 | Gross equals every order ever paid; refunded equals every ticket voided by refund or event cancel; holds after concurrent buying and refunding | 6, 8 | 06, 09 | green (audit 4, audit 5, test 09 concurrent buying and refunding, Wren's cancel race at 12:43) |
| W1 | Join needs a published, not-started event and `remaining` 0 (`409 not_sold_out`); twice is `409 already_on_waitlist` | 7 | 06 | part: all checked except an event that has started |
| W2 | Positions from 1, first come first served, close up when someone leaves or is promoted; leaving when not on the list is 404; `GET .../waitlist/me` | 7 | 06 | green |
| W3 | Released inventory promotes the first in line into a `pending` order for 1 ticket (or `paid` if free), removes them, fires `waitlist.promoted`; one person per unit; a failed promotion passes to the next | 7 | 06, 09 | green, except `waitlist.promoted` delivery, which is checked by test 08 on the fast instance |
| W4 | Released inventory returns to public sale only when the waitlist is empty | 7 | 06 | green |

## Check-in, attendees, CSV, covers
| # | Rule | Piece | Test | State |
|---|---|---|---|---|
| K1 | Check-in sets `checked_in` and `checked_in_at`; second is `409 already_checked_in`; exactly one of two simultaneous scans wins | 9 | 07, 09 | green (audit 2, and test 09 simultaneous scans) |
| K2 | Void ticket is `409 ticket_void`; unknown code or another event's ticket is 404 | 9 | 07 | green |
| K3 | Attendee list with `?q=` on name or email, case-insensitive substring, `%` and `_` literal | 9 | 07 | green |
| V1 | CSV import: `email,name,ticket_type` with header, UTF-8; each valid row issues a complimentary ticket (no order, no ledger) | 10 | 07 | green |
| V2 | Invalid rows skipped and reported `{row, reason}` (rows count from 1); valid rows still import | 10 | 07 | green |
| V3 | Needing more than `remaining` rejects the whole import with `409 sold_out` | 10 | 07 | green |
| V4 | Over 1 MB or over 1,000 data rows is `413 payload_too_large` | 10 | 07 | green |
| V5 | CSV export: `ticket_id,email,name,ticket_type,status,checked_in_at`, every ticket in every status, safe in Excel and Sheets | 10 | 07 | green |
| M1 | Cover upload: PNG and JPEG only by content (`400 unsupported_media_type`), over 5 MB is 413, replaces the old one | 11 | 07 | green |
| M2 | Cover served with the right `Content-Type`, for published events; `cover_url` on events, null when none | 11 | 07 | green |

## Webhooks
| # | Rule | Piece | Test | State |
|---|---|---|---|---|
| H1 | Create `201 {webhook, secret}` (secret shown once), list without secrets, delete, deliveries list with `status_code` and `created_at`; owner only | 12 | 08 | green (audit 2; deliveries list with `status_code` and `created_at` checked by test 08 on the fast instance at 12:29) |
| H2 | Only `http` and `https`; hosts resolving to loopback, private, link-local or metadata addresses are refused at registration and at delivery | 12 | 08 | part: refused at registration (audit 2, Airy's probes); delivery time read in the code and in Junior's tests, not tested from outside |
| H3 | `WEBHOOK_ALLOWED_HOSTS` exempts exact hostnames, ignoring case | 12 | 08 | part: an allowed private receiver got its deliveries (test 08 on the fast instance); case-insensitive matching read in the code, not tested from outside |
| H4 | Body `{id, type, created_at, data}`; `id` the same on every retry; `data` holds the API's objects; never ticket codes | 12 | 08 | part: `id`, `type`, `created_at`, `data.order`, no ticket codes, same `id` on every retry (test 08, fast instance) |
| H5 | Headers `X-Gatehouse-Timestamp`, `X-Gatehouse-Signature: sha256=<hex>` of HMAC-SHA256 over `timestamp.raw_body` | 12 | 08 | green (test 08, fast instance: the signature was recomputed from the secret and matched) |
| H6 | Asynchronous; never slows or fails the triggering request | 12 | 08 | part: a dead receiver did not slow a purchase (test 08, fast instance) |
| H7 | Non-2xx, redirect or 5 s timeout is a failure; redirects never followed; up to 5 attempts, waiting base × 2^(attempt−1) | 12 | 08 | part: a 500 and a redirect counted as failures, the redirect was not followed, retried until 200 (test 08). The 5 s timeout, the cap of 5 attempts and the exact waits are not tested from outside |
| H8 | Exactly one logical delivery per subscribed webhook per action, under concurrency and across a restart | 12 | 08 | part: one delivery per action seen from outside (test 08); the race and restart cases are covered by Junior's database-level tests, not from outside |
| H9 | Events: `order.paid`, `order.refunded`, `ticket.checked_in`, `waitlist.promoted`, `event.cancelled` | 5 to 9, 12 | 08 | green: all five delivered (test 08 on the fast instance, 12:44) |

## Addendum A: teams
Full text: `docs/ADDENDUM-A.md`. Released to us at 1:00 PM. Hidden tests: `hidden-tests/test_12_teams.py` (34, the rules) and `hidden-tests/test_13_team_webhooks.py` (2, what a lead's webhook receives; needs the fast instance).

| # | Rule | Piece | Test | State |
|---|---|---|---|---|
| TA1 | `POST /teams`: owner creates root teams; the lead of a team or of any ancestor creates child teams under it; other staff 403; `201 {team}` | T1 | 12 | green on main 7c21cef (Wren, 1:42) |
| TA2 | `GET /teams`: any org member, paginated, each with `id`, `name`, `parent_team_id` | T1 | 12 | green on main 7c21cef (Wren, 1:42) |
| TA3 | `PATCH /teams/{id}`: owner only, `name` and/or `parent_team_id`, `200 {team}` | T1 | 12 | green on main 7c21cef (Wren, 1:42) |
| TA4 | `DELETE /teams/{id}`: owner only, `204`; `409 team_not_empty` with child teams or events; removes its memberships | T1 | 12 | green on main 7c21cef (Wren, 1:42) |
| TA5 | `GET /teams/{id}/members`: any org member, paginated `{user, role}` | T1 | 12 | green on main 7c21cef (Wren, 1:42) |
| TA6 | `POST /teams/{id}/members` `user_id`, `role` (`lead` or `member`): `201 {team_id, user, role}`; user must be an org member, else 404; already in that team `409 already_member` whatever the role | T1 | 12 | green on main 7c21cef (Wren, 1:42) |
| TA7 | `DELETE /teams/{id}/members/{userId}`: `204`; not in it 404 | T1 | 12 | green on main 7c21cef (Wren, 1:42) |
| TA8 | Owners add and remove anywhere. A lead adds and removes members and leads in any team of their subtree, but can only add users already in a team of that subtree | T1 | 12 | green on main 7c21cef (Wren, 1:42) |
| TA9 | Only an owner can add a user to their first team or remove a user from their last team; a lead who tries gets 403, removing themselves included | T1 | 12 | green on main 7c21cef (Wren, 1:42) |
| TA10 | Staff without the right to manage a team get 403; teams of other orgs are 404 | T1 | 12 | green on main 7c21cef (Wren, 1:42) |
| TA11 | Teams nest up to 5 levels (root is 1); creating or moving so that any team would be deeper is `400 team_too_deep` | T1 | 12 | green on main 7c21cef (Wren, 1:42) |
| TA12 | A parent that is the team itself or a descendant is `400 team_cycle` | T1 | 12 | green on main 7c21cef (Wren, 1:42) |
| TA13 | Removing a user from the org removes them from all its teams | T1 | 12 | green on main 7c21cef (Wren, 1:42) |
| TA14 | Events carry `team_id` on every event object, null when none; settable on create and update; must be a team of the same org, else 404 | T2 | 12 | green on main 7c21cef (Wren, 1:42) |
| TA15 | On create: staff in teams may set no team or a team they would cover (else 403, D13); staff in no team may set any team | T2 | 12 | green on main 7c21cef (Wren, 1:42) |
| TA16 | Changing an event's team: owner, or leading both the current and the new team; leads cannot move to no team; anyone else who can see the event gets 403 | T2 | 12 | green on main 7c21cef (Wren, 1:42) |
| TA17 | Owners keep full access; owners in teams are unaffected | T1 | 12 | green on main 7c21cef (Wren, 1:42) |
| TA18 | Staff in no team keep access to every event | T1 | 12 | green on main 7c21cef (Wren, 1:42) |
| TA19 | Staff in at least one team see and manage only events they cover (no team, or a team in the subtree of one of theirs); never up or sideways | T2, T3 | 12 | green on main 7c21cef (Wren, 1:42) |
| TA20 | Events they can't see are 404 on every route that takes an event or something inside it: event, ticket types, publish, orders, tickets, check-in, attendees, CSV import and export, covers | T2, T3 | 12 | green on main 7c21cef (Wren, 1:42) |
| TA21 | Event lists, attendee lists, order lists, the ledger and CSV exports are filtered by the same rule | T2, T3 | 12 | green on main 7c21cef (Wren, 1:42) |
| TA22 | Public routes and buyers' own orders and tickets are not affected | T2, T3 | 12 | green on main 7c21cef (Wren, 1:42) |
| TA23 | A lead can refund orders of events they lead (403 on ones they cover but don't lead, D15) | T3 | 12 | green on main 7c21cef (Wren, 1:42) |
| TA24 | A lead can view the ledger: only entries for events they lead, and `summary` covers the same entries | T3 | 12 | green on main 7c21cef (Wren, 1:42) |
| TA25 | A lead can create, list and delete webhooks; sees and deletes only their own; their webhook receives only events for events they lead when the event fires; owner webhooks receive everything | T3 | 12, 13 | green on main 7c21cef (Wren, 1:42) |
| TA26 | A lead whose membership is removed keeps their webhooks, which receive nothing until they lead again | T3 | 12, 13 | green on main 7c21cef (Wren, 1:42) |
| TA27 | When a staff member leaves their last team they see every event again | T1 | 12 | green on main 7c21cef (Wren, 1:42) |
| TA28 | New codes: 400 `team_too_deep`, `team_cycle`; 409 `team_not_empty`, `already_member` | T1 | 12 | green on main 7c21cef (Wren, 1:42) |

## Addendum B: promo codes, fees and tax, seats, transfers
Full text: `docs/ADDENDUM-B.md`. Released to us at 1:45 PM. Hidden tests: `hidden-tests/test_14_promo.py`, `test_15_fees_tax.py`, `test_16_seats.py`, `test_17_transfers.py`.

| # | Rule | Piece | Test | State |
|---|---|---|---|---|
| TB1 | `POST /promo-codes` owner, staff: `201 {promo_code}`; `code` 4 to 32 letters, digits, hyphens, returned upper case, unique in the event without case, else `409 promo_code_taken` | B2 | 14 | green on main b4f44ab (Wren, 2:21) |
| TB2 | `discount_type` `percent` or `amount`; `discount_value` integer, 1 to 100 for percent, at least 1 for amount; `max_redemptions` optional integer of at least 1, null unlimited; `active` defaults true | B2 | 14 | green on main b4f44ab (Wren, 2:21) |
| TB3 | `ticket_type_ids` optional list of this event's ticket types; omitted or empty means all; another event's ticket type 400 | B2 | 14 | green on main b4f44ab (Wren, 2:21) |
| TB4 | `starts_at`, `ends_at` optional UTC; `ends_at` after `starts_at`. Responses include `id`, `redemptions`, `created_at` | B2 | 14 | green on main b4f44ab (Wren, 2:21) |
| TB5 | `GET /promo-codes` paginated; `PATCH` changes only `max_redemptions`, `ends_at`, `active`, any other field 400; lowering below `redemptions` is `409 max_redemptions_below_used`; no delete | B2 | 14 | green on main b4f44ab (Wren, 2:21) |
| TB6 | Order create takes an optional `promo_code`. Unknown for this event, inactive, outside its window, or applying to no ticket type in the order: `400 invalid_promo_code`, the same message for all four | B2 | 14 | green on main b4f44ab (Wren, 2:21) |
| TB7 | Reached `max_redemptions`: `409 promo_code_exhausted`. Same user again while their first order is pending or was paid: `409 promo_code_already_used` | B2 | 14 | green on main b4f44ab (Wren, 2:21) |
| TB8 | One redemption per order, counted from creation; released when the order expires or is cancelled before payment; a refund never releases it | B2 | 14 (fast) | green on main b4f44ab (Wren, 2:21) |
| TB9 | `max_redemptions` never exceeded and no user redeems twice when many orders arrive at once | B2 | 14 | green on main b4f44ab (Wren, 2:21) |
| TB10 | The promo code is part of the idempotency body: same key with a different code, or a code where there was none, is `409 idempotency_conflict`; a replay is not another redemption | B2 | 14 | green on main b4f44ab (Wren, 2:21) |
| TB11 | Waitlist promotions never use promo codes | B2 | 14 | green on main b4f44ab (Wren, 2:21) |
| TB12 | Promo routes follow addendum A: 404 for staff in teams on events they do not cover | B2 | 14 | green on main b4f44ab (Wren, 2:21) |
| TB13 | Ticket type `fee_cents` 0 to 100,000,000, default 0, on create and PATCH; event `tax_rate_bps` 0 to 2,500, default 0, on create and PATCH; both on public responses | B1 | 15 | green on main 54d9655 (Wren, 2:13) |
| TB14 | Each ticket stores `price_paid_cents` (price minus promo discount), `fee_cents`, `tax_cents` = (price paid + fee) x bps / 10,000 rounded to the nearest cent, halves up | B1 | 15 | green on main 54d9655 (Wren, 2:13) |
| TB15 | Promo discount per ticket: `floor(price x value / 100)` for percent, `min(value, price)` for amount, only on eligible ticket types, never on fees | B1, B2 | 14, 15 | green on main b4f44ab (Wren, 2:21) |
| TB16 | Orders return `subtotal_cents`, `discount_cents`, `fees_cents`, `tax_cents`, `total_cents` (= subtotal - discount + fees + tax), each the sum over tickets | B1 | 15 | green on main 54d9655 (Wren, 2:13) |
| TB17 | An order is free only when its total is 0; price 0 with a fee is not free | B1 | 15 | green on main 54d9655 (Wren, 2:13) |
| TB18 | Changing a price, a fee or the tax rate never changes existing orders | B1 | 15 | green on main 54d9655 (Wren, 2:13) |
| TB19 | CSV import tickets cost nothing: price, fee and tax all 0 | B1 | 15 | green on main 54d9655 (Wren, 2:13) |
| TB20 | A refund returns price paid + tax per ticket, never the fee. Event cancel returns price paid + fee + tax. Each void ticket records `refunded_cents`; a refund's `amount_cents` is their sum | B1 | 15 | green on main 54d9655 (Wren, 2:13) |
| TB21 | Ledger: a `payment` entry is the order total; `summary` gains `fees_cents` and `tax_cents` (charged and not refunded, D28); `refunded_cents` is the sum over void tickets | B1 | 15 | green on main 54d9655 (Wren, 2:13) |
| TB22 | Seated ticket type: created with `seats` (1 to 5,000 labels of 1 to 10 letters, digits, hyphens, unique without case) instead of `quantity`; both or neither 400; `quantity` is the count; `seated` on every ticket type response; `remaining` is the available seats | B3 | 16 | green on main 78f725b (Wren, 2:32) |
| TB23 | PATCH with `seats` or `quantity` on a seated type is 400 | B3 | 16 | green on main 78f725b (Wren, 2:32) |
| TB24 | `GET /events/{id}/ticket-types/{ttId}/seats`: anyone, published events, paginated `{label, status}` in creation order; status `available`, `held`, `sold`; freed seats are available again | B3 | 16 | green on main 78f725b (Wren, 2:32) |
| TB25 | An order line for a seated type sends `seats`; `quantity` on a seated type, `seats` on an unseated one, an unknown label or the same seat twice is `400 validation_error`; `max_per_order` counts seats | B3 | 16 | green on main 78f725b (Wren, 2:32) |
| TB26 | Any requested seat not available: nothing held, `409 seat_unavailable` | B3 | 16 | green on main 78f725b (Wren, 2:32) |
| TB27 | Seat order in a line does not make an idempotency body different | B3 | 16 | green on main 78f725b (Wren, 2:32) |
| TB28 | Tickets carry `seat` (null when unseated); check-in, attendee lists and CSV exports show it; the export has a `seat` column after `ticket_type` | B3 | 16 | green on main 78f725b (Wren, 2:32) |
| TB29 | A seat is never held or sold twice; overlapping orders at once each get a normal answer | B3 | 16 | green on main 78f725b (Wren, 2:32) |
| TB30 | Waitlist on a seated type: a freed seat goes to the first in line as a pending order for that seat | B3 | 16 (fast) | green on main 78f725b (Wren, 2:32) |
| TB31 | CSV import rows for a seated ticket type are invalid and reported in `errors` | B3 | 16 | green on main 78f725b (Wren, 2:32) |
| TB32 | `GET /api/tickets/{id}` and `POST /api/tickets/{id}/transfer`: the current holder only (email match without case); anyone else 404, the buyer included once it has moved on | B4 | 17 | green on main 78f725b (Wren, 2:32) |
| TB33 | Only a valid ticket transfers: void `409 ticket_void`, checked in `409 ticket_checked_in`; event not published or already started `409 transfer_closed` | B4 | 17 | green on main 78f725b (Wren, 2:32) |
| TB34 | `to_email` must be a valid email and not the holder's own, else 400; the recipient needs no account | B4 | 17 | green on main 78f725b (Wren, 2:32) |
| TB35 | At most 3 transfers; the fourth is `409 transfer_limit_reached` | B4 | 17 | green on main 78f725b (Wren, 2:32) |
| TB36 | A transfer sets `holder_email`, issues a new `code`, adds 1 to `transfer_count`; id, order, seat and cost stay; the old code is 404 at check-in at once | B4 | 17 | green on main 78f725b (Wren, 2:32) |
| TB37 | The new holder sees the ticket in `/me/tickets`; the previous holder does not | B4 | 17 | green on main 78f725b (Wren, 2:32) |
| TB38 | `ticket.transferred` webhook: the ticket without its code, plus `from_email` and `to_email`; accepted as a webhook event type | B4 | 17 (fast) | green on main 78f725b (Wren, 2:32) |
| TB39 | The buyer's order views show every ticket, without `code` for tickets someone else holds, with `holder_email`; owners and staff still see codes; attendee lists and exports show the current holder | B4 | 17 | green on main 78f725b (Wren, 2:32) |
| TB40 | Races: transfer against check-in, refund and another transfer each have exactly one winner | B4 | 17 | green on main 78f725b (Wren, 2:32) |
| TB41 | A transferred ticket that is refunded is void for its new holder; the refund goes to the buyer | B4 | 17 | green on main 78f725b (Wren, 2:32) |
| TB42 | New codes: 400 `invalid_promo_code`; 409 `promo_code_taken`, `promo_code_exhausted`, `promo_code_already_used`, `max_redemptions_below_used`, `seat_unavailable`, `transfer_closed`, `transfer_limit_reached` | B1 to B4 | 14 to 17 | green on main 78f725b (Wren, 2:32) |

## Non-functional
| # | Rule | Piece | Test | State |
|---|---|---|---|---|
| N1 | p95 under 500 ms with 50 clients on public event list and detail, order detail, org order list, attendee list, ledger, order creation; org with 100 events, 10,000 tickets, 5,000 ledger entries | 13 | Junior's load run | green on our machine: the spec's dataset, 50 clients, 60 s, every named route p95 under 90 ms (Wren, 12:25). Worst case for order creation, all 50 clients on one ticket type: 138 and 127 ms after D11 (Wren, 12:37). The judges' machine may differ |
| N2 | No secrets in logs or in responses where they don't belong | all | review | green on what was checked (Wren, 12:51): a session token, a password, a wrong password, a webhook secret, a ticket code and both test card numbers each appear 0 times in the app log and the database log on main. In a full database dump the tokens and passwords appear 0 times (stored hashed); the webhook secret and the ticket code are stored as they are, because the app must sign with one and show the holder the other |
| N3 | No hardcoded credentials; config from compose environment | 1 | review | part: no credential literal in the Go code (searched); config comes from the compose environment. `docker-compose.yml` carries a default database password so `up` needs no setup, listed in the README's known limitations |

## Hand-in
| # | Item | Owner | State |
|---|---|---|---|
| S1 | Repo public | Wren | public at 3:24 PM on Justin's word; a clone with no sign-in works |
| S2 | `README.md`: architecture, how to run tests, known limitations | Wren | started |
| S3 | `HARNESS.md`: agent setup, where the harness files live, how to use it | Wren | started (written; needs a truth pass before hand-in) |
| S4 | `DECISIONS.md` | Wren | started |
| S5 | Link emailed to the host before 7:00 PM, Justin's name in the subject | Wren | sent after this file's last commit, so it is not recorded here |
