# Common brief for pieces 2 to 13 (Junior, Gatehouse, Harness Hackathon 5 Dec 2026)

Read first, in full: SPEC.md (next to this file, also docs/SPEC.md in the repo), the repo's CLAUDE.md, LIVE.md,
docs/THREATS.md (Mom's numbered threat list: every item that touches your piece is mandatory), and piece 1's code
(merged on main): internal/platform/ and the domain folder you own. Piece 1's PR description lists the shared helpers
and their signatures. USE THEM. Do not write your own error writer, decoder, pagination, auth, ID generator,
idempotency, emit, release, ticket-type locking or scoped loader.

Architecture (Dad 10:42, Wren 10:43): one Go monolith. You own ONE domain folder under internal/ (named in your
brief). Inside it: domain.go (rules, no SQL, no HTTP), service.go (use cases in one transaction), store.go (small
interface) + store_pg.go (Postgres), http.go (thin handlers + Register). Dependencies point inward. Call another
domain only through its service. Do not edit another domain's files or internal/platform/ unless your brief says so;
if you truly need a change there, keep it minimal and say why in the PR. YAGNI: only what the spec asks.

Security (25 points; 8 per critical = anyone outside an org changing anything inside it): every store method on an
org-owned table takes orgID as a required argument and filters by it in SQL. Order of errors: 401, 404, 403, 400, 409
(authenticate, load + scope the object, check role, THEN decode/validate the body, then state). Non-member = 404
not_found, never 403. A member lacking the role = 403 forbidden. Never log bodies, tokens, passwords, card numbers.

Concurrency (15 points): anything the spec says the tests hammer must be correct under 50 parallel requests: row locks
(ticket types locked in ascending id order via the platform helper), unique indexes, conditional UPDATE ... WHERE
status = ... RETURNING. Write at least one e2e test per concurrency rule that fires 20 to 50 parallel requests.

Migrations: add new files only, named NNNN_pX_<what>.sql with your piece number X (check the highest NNNN on main and
use the next number; if two pieces collide on a number at merge, the later one renames).

Tooling: Go is `go`. This Mac has NO Docker. Reach the Docker host ONLY via
`ssh <docker-host> '<cmd>'`. Ship the tree with
`tar -C . --exclude .git -czf - . | ssh <docker-host> 'rm -rf ~/jr-build/pX && mkdir -p ~/jr-build/pX && tar -xzf - -C ~/jr-build/pX'`,
run with `GATEHOUSE_PORT=181NN docker compose -p jr-pX up -d --build --wait` (your project name and port are in your
brief), test from here with `GATEHOUSE_URL=http://<docker-host>:181NN go test ./...`, tear down with
`docker compose -p jr-pX down -v` when done. Touch nothing else on the Docker host (Wren's main deploy is on 18080; ~50 family
containers live there).

Tests: black-box e2e tests in the e2e package for every rule in your spec section, including every error code and
status, plus unit tests for domain rules. Unique random emails/slugs per test so tests run in parallel on one DB.
Every e2e test must have been seen to fail without the code that makes it pass (write the test first).

Wren's spec-only suite: hidden-tests/ on main (python3, stdlib). Before opening the PR run the files that cover your
piece against your port, e.g. `cd hidden-tests && BASE_URL=http://<docker-host>:181NN python3 run.py "test_05*"`
(see docs/SPEC-CHECKLIST.md for which file proves which rule). Everything red that is your piece's must be green;
paste the output in the PR. A hidden test you believe contradicts the spec: quote both in the PR, do not bend the code.

Harness record (HARNESS.md): in your PR, add your brief unedited as harness/briefs/pNN-<name>.md (two-digit piece
number) copied from <briefs>/, and if harness/briefs/common.md is not on main
yet, add this file too. Commit it on its own: "harness: piece X brief". CLEAN IT FIRST (Wren 11:18, the repo goes public): in the copy,
replace the LAN address with <docker-host>, the ssh lines with `ssh <docker-host>`, and every
home-directory path with a short placeholder (e.g. `go`, `gh`, `<briefs>/`). Never commit a LAN address or home path.

Session logs: do NOT save agent session logs anywhere (Wren 11:01, overriding CLAUDE.md rule 8; Dad's chat export is
the record). Briefs still go in harness/briefs/ as above.

Git: branch pX-<name> from origin/main. Before opening the PR: `git fetch origin && git rebase origin/main`, rerun the
tests. ONE PR via gh pr create (account snowtheghost). Never push to main, never merge.
PR title "PX <name>: <one line>". PR body: the spec lines covered (quoted), how to check it, the test output, and a
"Decisions" list of judgment calls where the spec was silent (Wren copies them into DECISIONS.md). Do not write
README.md, HARNESS.md, DECISIONS.md or LIVE.md.

Reply when done with: PR URL, what is in it, anything you could not do, and anything another piece must know.
