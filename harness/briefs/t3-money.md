# Piece T3: teams on the money side (Addendum A)

Built IN PARALLEL with T1 (teams, branch t1-teams, pushed after every commit) and T2 (event side, branch t2-events).
Read first: docs/ADDENDUM-A.md (the contract, its text wins), DECISIONS.md D12 to D19, docs/THREATS.md T21 to T28,
docs/SPEC-CHECKLIST.md rows TA1 to TA28, common.md (all rules), and <briefs>/t1-teams.md
(what T1 builds: tables teams/team_members, events.team_id, the ONE shared scope). Wren's rulings: an event with NO team is covered
by everyone and led by nobody; D15 refund of an event you cover but do not lead is 403, of one you cannot see 404; D16 ledger and
webhook routes: owner sees all, a lead sees their own slice, staff who lead nothing (including a former lead) get 403; a former
lead's webhooks stay stored and receive nothing; an owner's webhook list shows every webhook of the org, leads' included.

## The scope you must use (T1 builds it; do not write your own)
`(*teams.Service).ScopeFor(ctx, q db.Q, orgID, userID string, role httpx.Role) (teams.Scope, error)`. Owner: All() true. Staff in
no team: covers everything, leads nothing. Staff in teams: Covers(teamID *string) (true for nil), Leads(teamID *string) (false
for nil), LeadsAny(), plus covered and led id sets for SQL filters written `(e.team_id IS NULL OR e.team_id = ANY($n))` (led: no
NULL branch), set as a parameter. Fetch origin/t1-teams every few minutes and `git rebase origin/t1-teams` once its scope commit is
there; until then code against exactly that API (if T1's final names differ, follow T1). When T1 merges (squash),
`git rebase --onto origin/main <the t1-teams commit you were on>`; check `git log origin/main..HEAD` shows only your commits.

## You build (T3 only)
1. Orders: the org order list is filtered to covered events in SQL; GET /api/orders/{orderId} for org staff who are not the
   buyer is 404 when they do not cover the event. The buyer's own access (order detail, /api/me/orders, /api/me/tickets, pay,
   cancel) is unchanged (rule 9).
2. Refunds (existing route): owner as before; a lead of the event: allowed; a staff member who covers but does not lead it: 403;
   cannot see it: 404 (D15). The route's role set must now admit staff, then decide by scope. Error order unchanged.
3. Ledger: owner sees all as before; a lead sees only entries whose order's event they lead, and `summary` is computed in SQL over
   exactly those entries on every page; staff who lead nothing: 403 (D16).
4. Webhooks: leads can create, list and delete; a lead lists and deletes only their own (another's webhook is 404 to them); an
   owner lists all and deletes any; staff who lead nothing get 403. Add the creator to the webhook row (migration
   0004_t3_<what>.sql; T1 uses 0002, T2 0003): created by an owner = receives everything; created by a lead = at EMIT time it
   receives an event only if its creator then leads that event (same transaction as the emit, so "when the event fires").
   Change Emit so it knows the event: e.g. `EmitForEvent(ctx, tx, orgID, eventID, type, data)` that filters lead-owned webhooks
   with one SQL join through team_members and the team subtree, and switch EVERY Emit call site in every domain to it (orders,
   payments, checkin, waitlist, events cancel): T3 owns those lines; T2 is told not to touch them. Delivery of rows already in
   the outbox is unchanged.
5. Tests first (seen red): e2e for each rule above, a lead in a child team vs a parent team (no upward or sideways access, rule 7),
   ledger slice and its summary equal to the listed entries over several pages, lead webhooks receiving only led events (check
   outbox rows, or the receiver if reachable), a former lead's webhook receiving nothing, owner webhooks receiving everything,
   buyers unaffected, and a refund by a lead racing that lead's removal from the team.

Host: the docker host ONLY via `ssh <docker-host> '<cmd>'`, compose project jr-t3, port 18123,
`down -v` when done. Push t3-money after every commit (Jan reads along). Before the PR: rebase onto main (T1 merged by then, or
onto origin/t1-teams if not, saying so), build on it, go vet, gofmt, go test ./..., run EVERY file in hidden-tests/ (Wren's team
tests are there). ONE PR to main titled "T3 teams on the money side: orders, refunds, ledger, webhooks (Addendum A)". Copy this
brief, cleaned (no LAN addresses or home paths), to harness/briefs/t3-money.md. Never push to main, never merge.
