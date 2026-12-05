# Piece T1: teams (Addendum A), the base every other addendum piece builds on

Read first: docs/ADDENDUM-A.md (the contract, its text wins), DECISIONS.md D12 to D19, docs/THREATS.md T21 to T28,
docs/SPEC-CHECKLIST.md rows TA1 to TA28, LIVE.md, common.md (all its rules still apply), and the base code in
internal/orgs, internal/events, internal/platform. Wren's rulings so far:
- D12: a lead adding a user who is not an org member gets 404 (error order 401, 404, 403, 400, 409 is unchanged).
- D18: team lists and team member lists are open to every org member, in teams or not.
- D19 (1:04 PM): a parent_team_id that is not a team of this org is 404.
- An event with NO team is covered by everyone (staff in teams still see and manage it); nobody leads it.

## You build (T1 only)
1. Migration (new file, next number): table `teams` (seq, id, org_id, name, parent_team_id NULL, created_at), UNIQUE (id, org_id),
   parent FK (parent_team_id, org_id) -> teams (id, org_id). Table `team_members` (seq, team_id, org_id, user_id, role
   CHECK lead|member, created_at, PK (team_id, user_id)) with FK (team_id, org_id) -> teams (id, org_id) ON DELETE CASCADE and
   FK (org_id, user_id) -> memberships (org_id, user_id) ON DELETE CASCADE: that is how "removing a user from the org removes
   them from all its teams" and "deleting a team removes its memberships" hold, race-free, with no code in orgs. Column
   `events.team_id` NULL with FK (team_id, org_id) -> teams (id, org_id) (NO ACTION, so a team with events cannot vanish).
   Indexes for: teams by org and parent, team_members by (org_id, user_id), events by (org_id, team_id).
2. `team_id` on EVERY event object (null when none): add it to events' column list / scan so every route that renders an event
   carries it. Do NOT add setting or moving it on create/PATCH, and do NOT filter events: that is T2.
3. The seven routes in internal/teams (domain folder like the others, through httpx.Org and c.Decode, shared pagination):
   POST/GET /teams, PATCH/DELETE /teams/{teamId}, GET/POST /teams/{teamId}/members, DELETE /teams/{teamId}/members/{userId}.
   Team object: id, org_id, name, parent_team_id, created_at. Member item: {user, role} with the same user shape as the
   org members list. POST members returns 201 {team_id, user, role}. Name: use the base spec's rule for names if it has one
   for orgs/events, otherwise 1 to 200 characters after trimming, else 400 validation_error; record it as a decision.
   Every rule of "Managing teams" and "Constraints": owner-only root teams and PATCH and DELETE; a lead of the parent or of
   any ancestor creates children; owners add/remove anywhere; a lead adds/removes members and leads anywhere in a subtree
   they lead, but may only add users already in a team of that subtree; only an owner adds a user to their FIRST team or
   removes them from their LAST team (a lead gets 403, removing themselves too); 409 already_member whatever the role;
   removing a non-member of the team is 404; teams of other orgs 404; staff without the right 403; role not lead|member 400;
   depth: root is level 1, max 5 levels, create or move making ANY team deeper than 5 is 400 team_too_deep (a move counts the
   moved subtree's height); parent = itself or a descendant is 400 team_cycle; PATCH may set parent_team_id to null (root);
   DELETE with child teams or ANY events (cancelled too, D17) is 409 team_not_empty. Error order 401, 404, 403, 400, 409.
4. THE ONE SHARED SCOPE every other piece must use (T2 and T3 start from it, so make it small and obvious):
   `teams.Scope` loaded by one exported call such as `(*teams.Service).ScopeFor(ctx, q db.Q, orgID, userID string, role httpx.Role)`.
   Owner: sees and leads everything (no query needed). Staff in no team: covers every event, leads nothing. Staff in teams:
   Covered = union of the subtrees of every team they belong to; Led = union of the subtrees of teams where they are lead
   (one recursive CTE). Methods: Covers(teamID *string) (true when nil), Leads(teamID *string) (false when nil unless owner),
   LeadsAny(), All(), plus the id sets for SQL filters written as `(e.team_id IS NULL OR e.team_id = ANY($n))` with the set
   as a parameter (rule 16: never string-built). Document in a comment exactly how T2 and T3 call it. internal/teams must not
   import events/orders/payments/webhooks (they will import teams).
5. Concurrency (tests must show each one red without the lock):
   - every create / PATCH / DELETE of a team takes `pg_advisory_xact_lock(hashtextextended('teams:' || org_id, 0))` FIRST,
     then reads the tree, so two moves cannot build a cycle or exceed depth together; member add/remove take the SHARED form
     of the same lock first (a team cannot move out of a lead's subtree mid-check).
   - first-team / last-team rule: after the tree lock, lock the target user's memberships row (org_id, user_id) FOR UPDATE, then
     count their teams, so two lead removals cannot together take a user out of their last team.
   - DELETE team: tree lock, then the team row FOR UPDATE, then count children and events. An event inserted into that team
     concurrently either commits first (delete then sees it: 409) or fails its FK after the delete: T2 maps that to 404, say so.
   Lock order to keep everyone deadlock free: tree advisory lock, then memberships row, then team rows. Never lock events,
   orders or ticket types in T1.
6. Tests first (seen red): e2e for every route, rule and error code above, each first/last-team case, depth at exactly 5 and 6
   (create and move), cycle to self and to a descendant, delete with child / with event / with cancelled event, cross-org 404s,
   removing a user from the org empties their teams; races: two moves forming a cycle, two lead removals of a user's last two
   teams, 30 concurrent adds of one user to one team (one 201), delete racing a child create. Unit tests for the scope.

Ports and host: the docker host ONLY via `ssh <docker-host> '<cmd>'`, compose project jr-t1,
port 18121, `down -v` when done. Before the PR: `git fetch origin && git rebase origin/main`, build ON main, go vet, gofmt,
go test ./..., the full hidden suite (Wren is adding team tests to hidden-tests/ now: run every file there), push the branch
after every commit (Jan reads along), ONE PR to main titled "T1 teams: tables, routes, rules and the shared scope (Addendum A)"
with the spec lines covered, decisions you made where the text is silent, and what T2 and T3 must know. Copy this brief,
cleaned (no LAN addresses or home paths), to harness/briefs/t1-teams.md. Never push to main, never merge.
