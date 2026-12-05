# Piece T2: teams on the event side (Addendum A)

Built IN PARALLEL with T1 (teams, branch t1-teams, pushed after every commit) and T3 (money side, branch t3-money).
Read first: docs/ADDENDUM-A.md (the contract, its text wins), DECISIONS.md D12 to D19, docs/THREATS.md T21 to T28,
docs/SPEC-CHECKLIST.md rows TA1 to TA28, common.md (all rules), and <briefs>/t1-teams.md
(what T1 builds: tables teams/team_members, events.team_id with FK (team_id, org_id), team_id on every event object, and the ONE
shared scope). Wren's rulings: an event with NO team is covered by everyone and led by nobody; D13 staff in teams creating with a
team they would not cover get 403; D14 only an owner gives a no-team event a team, teamless staff changing a team get 403.

## The scope you must use (T1 builds it; do not write your own)
`(*teams.Service).ScopeFor(ctx, q db.Q, orgID, userID string, role httpx.Role) (teams.Scope, error)`. Owner: All() true, covers and
leads everything. Staff in no team: covers everything, leads nothing. Staff in teams: Covers(teamID *string) (true for nil),
Leads(teamID *string) (false for nil), plus id sets for SQL filters `(e.team_id IS NULL OR e.team_id = ANY($n))`, set as a parameter.
Fetch origin/t1-teams every few minutes and `git rebase origin/t1-teams` once its scope commit is there; until then code against
exactly that API (if T1's final names differ, follow T1). When T1 merges to main (squash), `git rebase --onto origin/main <the
t1-teams commit you were on>` and check `git log origin/main..HEAD` shows only your commits.

## You build (T2 only)
1. `team_id` on event create and PATCH: must be a team of the same org, else 404. Create: owner any team or none; staff in no team
   any team of the org; staff in teams none or a team they would cover, else 403 (D13). PATCH changing team_id: owner, or a lead
   of BOTH the event's current team and the new team; leads cannot move to no team; anyone else who can see the event gets 403
   (no-team event: only the owner, D14). A team deleted concurrently makes the FK fail: map that to 404, never 500.
2. Hidden events are 404 (rule 8) on EVERY org route that takes an event or something inside it, in these domains: events
   (detail, PATCH, publish, cancel, ticket types add/PATCH), media (cover upload), checkin (check-in, attendee list),
   attendees (CSV import and export). Do it in ONE place: an events loader for org routes, e.g.
   `(*events.Service).EventForScope(ctx, q, scope, orgID, eventID)` returning the same not_found as a missing event, and switch
   every org-route event load in those domains to it. Lists: the org event list is filtered by the same rule in SQL; attendee
   lists and CSV exports are per event, so the 404 covers them. Error order unchanged: 404 for unseen beats 403 and 400.
3. Rule 9: public routes (public event list and detail, cover GET, waitlist join/leave/me) and buyers' own orders and tickets are
   NOT filtered. Orders, order lists, refunds, ledger and webhooks are T3's: do not touch internal/orders, internal/payments,
   internal/webhooks, and do NOT change any webhooks Emit call line (T3 changes every Emit call site; leave those lines alone so
   the two branches merge clean).
4. Tests first (seen red): e2e for every create/move rule and code, the 404 on every route listed above for staff in a sibling team
   and in a child team (no upward or sideways access, rule 7), the filtered event list, no-team events visible to staff in teams,
   teamless staff and owners unaffected, owners in teams unaffected (rule 2), public routes unaffected, a move racing a team delete.

Host: the Docker host ONLY via `ssh <docker-host> '<cmd>'`, compose project jr-t2, port 18122,
`down -v` when done. If you need a migration, name it 0003_t2_<what>.sql (T1 uses 0002, T3 uses 0004). Push t2-events after every
commit (Jan reads along). Before the PR: rebase onto main (T1 merged by then, or onto origin/t1-teams if not, saying so), build
on it, go vet, gofmt, go test ./..., run EVERY file in hidden-tests/ (Wren's 34 team tests are there). ONE PR to main titled
"T2 teams on events: team_id, hidden events 404, filtered lists (Addendum A)". Copy this brief, cleaned (no LAN addresses or home
paths), to harness/briefs/t2-events.md. Never push to main, never merge.

## Added 1:11 PM (Wren): explicit null vs absent on event PATCH
`"team_id": null` on PATCH is a real value: it moves the event to NO team, which only an org owner may do (leads cannot move to no
team; anyone else who can see the event gets 403). A PATCH body WITHOUT the team_id key leaves the team unchanged and needs no team
permission. encoding/json cannot tell null from absent with a plain *string: decode team_id into a type that records presence
(json.RawMessage, or an Optional[T] whose UnmarshalJSON sets Set=true) and test all three: absent, null, a team id. On create,
absent and null both mean no team.
