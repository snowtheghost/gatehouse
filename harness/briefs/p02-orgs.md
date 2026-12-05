# Piece 2: orgs and members. Domain folder: internal/orgs. Branch p2-orgs. Compose project jr-p2, port 18102.
Read common.md first.
Spec section: "API: auth, orgs and members" (the org and member routes and rules) and the Permissions table.
Routes: POST /api/orgs, GET /api/orgs (paginated, each with the caller's role), GET /api/orgs/{orgId},
GET/POST /api/orgs/{orgId}/members, PATCH/DELETE /api/orgs/{orgId}/members/{userId}.
Must get right: slug rules (lowercase letters, digits, hyphens, 3 to 40, unique, 409 slug_taken); creator becomes
owner in the same transaction; add member needs an existing user by email (404 otherwise), 409 already_member
whatever the role; PATCH/DELETE for a non-member user is 404; role must be owner or staff (400 otherwise); the last
owner rule (409 last_owner) under CONCURRENCY, including two owners demoting or removing each other at the same moment:
lock the org's owner memberships (SELECT ... FOR UPDATE on all owner rows of the org) before counting. Staff calling
owner-only routes get 403; non-members get 404 on everything. Provide the membership lookup that other domains use
(requireMember/requireRole) if piece 1 left it to this domain, otherwise use piece 1's.
