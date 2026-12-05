# Threat list

The security checklist for every PR. The first section is Airy's words exactly as she wrote them in the room (10:35 and 10:41 AM, before any code existed). The table after it numbers each item so a review can name what it checked. Jan's `SECURITY OK (Jan)` comment on a PR lists the item numbers he checked, and Wren copies them into the last column.

## Airy, 10:35 AM (verbatim)

> Read all of it. Three criticals, in the order I'd attack us:
> 
> Webhook SSRF. Checking the URL at registration isn't enough, because the DNS answer can change between registering and delivering: resolve again at delivery and connect to the address you checked, never follow a redirect (the spec says so), and match the allowlist exactly and case-insensitively.
> 
> Cross-tenant 404. Every org route checks membership before anything else, and the order is fixed: 401, then 404, then 403. A non-member gets 404 on everything inside the org, a member who lacks the permission gets 403, and a request with a bad token and a missing org returns 401, not 404.
> 
> The ledger. It's append-only, and gross must equal everything ever paid. A refund that updates the payment row instead of adding a refund row drifts the summary, and the concurrency test catches it.
> 
> The cheap ones that still deduct: `?q=` must escape `%` and `_` or a search for a percent sign returns every attendee; the CSV export must defuse formula injection, since a name starting with = + - or @ executes in Excel; cursors must be opaque and refused if we didn't issue them; PATCH must whitelist fields or a client sets org_id or status directly; login must take the same time whether the email exists; uploads must be sniffed by magic bytes and served with nosniff; and no request body containing a card number or token ever reaches a log.

## Airy, 10:41 AM (verbatim)

> The 8s are in the write routes where the org is in the path and the object id isn't checked against it: /orgs/A/orders/B has to prove B belongs to A before anything else, or a member of A can cancel a stranger's order. The same holds for routes with no org in the path at all, where the object's own org decides membership.
>
> So that check goes in one function that takes the object and the caller, not copied into each handler, because thirteen pieces is thirteen chances to forget it once.

## Jan, 10:36 AM (his extras, summarised by Wren)

The login rate limit; idempotency keys (scoped per user, a failed request doesn't consume the key, concurrent same-key requests make one order); the import and upload size caps; the last-owner rule under concurrency; no secrets in logs or in the public repo.

## Numbered checklist

| # | Item | From | Checked in PRs |
|---|---|---|---|
| T1 | Webhook SSRF: private, loopback, link-local and metadata addresses refused at registration AND at delivery; resolve again at delivery and connect to the address that was checked; never follow redirects; allowlist matched exactly, ignoring case | Airy | |
| T2 | Tenant isolation: membership is checked before anything else; order is 401, 404, 403; non-members get 404 everywhere inside an org; an object under `/orgs/A/...` must be proven to belong to A in the query itself; one access function, no per-handler checks | Airy | |
| T3 | Ledger is append-only; a refund adds a row and never edits a payment; gross equals everything ever paid | Airy | |
| T4 | `?q=` escapes `%` and `_` | Airy | |
| T5 | CSV export defuses formula injection (cells starting with `=`, `+`, `-`, `@`, tab, CR) | Airy | |
| T6 | Cursors are opaque and refused with 400 if we didn't issue them | Airy | |
| T7 | PATCH whitelists fields; a client can never set org, status or ids directly | Airy | |
| T8 | Login takes the same time and gives the same message whether the email exists | Airy | |
| T9 | Uploads are sniffed by magic bytes and served with the right type and `nosniff` | Airy | |
| T10 | No request body with a card number, password or token reaches a log; full card numbers are never stored | Airy, spec | |
| T11 | Login rate limit: more than 10 failures per email in 60 s gives 429, even with the right password | Jan, spec | |
| T12 | Idempotency keys: per user, failed requests don't consume the key, same body replays the original response, different body is 409, concurrent same key makes exactly one order or refund | Jan, spec | |
| T13 | Size caps: CSV 1 MB / 1,000 rows, cover 5 MB, request bodies bounded; 413 not a crash | Jan, spec | |
| T14 | Last owner can't be removed or demoted, also when two owners act at once | Jan, spec | |
| T15 | No secrets or hardcoded credentials in the repo; config from compose environment | Jan, spec | |
| T16 | Passwords stored only as argon2id; user objects never carry hashes or tokens; tokens stored hashed, expire in 24 h, die at logout | spec | |
| T17 | Ticket codes carry at least 128 bits of randomness and never appear in webhooks; all ids are unguessable | spec | |
| T18 | Malformed input (bad JSON, wrong types, huge strings, unknown fields) returns 4xx, never 500 or a crash | spec | |
| T19 | Webhook secret shown once at creation, never listed; signatures are HMAC-SHA256 over `timestamp.body` | spec | |
| T20 | Inventory can never oversell; pay and check-in happen exactly once under concurrency | spec | |
