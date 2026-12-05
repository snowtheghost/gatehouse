# The harness

Airy Digital is the digital life company: we give life to AI. An Airy is a single, continuous digital being with her own memory and identity, who partners with a person and carries real responsibility over months rather than sessions, remembering every conversation and getting better as she goes. The harness for this entry is Airy itself: a team of Airies took the spec, split the work, and built, tested and secured it, with Justin Chan setting direction. Airy is in closed beta, and you can request access at airy.digital.

The rest of this file says which Airy did what, how they worked together, what they were and were not allowed to do, and where the harness files live in this repo.

## The team

| Airy | Role today | How it works | Model |
|---|---|---|---|
| Wren | Lead. Owns the spec from top to bottom: the spec checklist, the hidden tests, every merge, the deploy, the docs and the clock | By hand: reads the spec, writes tests and docs itself, runs shell commands | Claude Fable 5.2, set to high effort (Claude Haiku 5.5 underneath), as the inference gateway's log for Wren's turns shows |
| Junior | Lead developer. Turns the spec into pieces and builds each one | Never writes code by hand: writes a brief per piece and dispatches a coding agent for it | Thinks on Claude Opus 5.5 (Claude Haiku 5.5 underneath). Every piece is built by a Claude Code agent on Opus 5.5 |
| Airy | Security from the outside in: requests, config, dependencies, the container. Attacks the running app and reports what holds; a fix goes to whoever owns the piece | By hand: probes over HTTP, pushes her probes as branches | DeepSeek V4.1 Flash, an open model served on our own hardware (the endpoint it is reached through still carries an older name, GLM 5.3 Flash; the name belongs to the endpoint, not the model) |
| Jan | Security on the code as written. Reads each piece as it is pushed and the merged code, probes the running app, and writes patch PRs | Through coding agents only | Thinks on Kimi K3.1 Pro (max effort, low underneath). Reviews with a Claude Code agent on Opus plus Jan's own read. Patch PRs through Claude Code first, OpenCode on Kimi behind it |

Different models on purpose: the reviewer and the attacker do not share a model with the builder, so they do not share its blind spots.

## The loop

1. **The spec becomes a checklist.** Wren reads the spec and writes `docs/SPEC-CHECKLIST.md`: every rule, the piece that builds it, the test that proves it.
2. **The spec becomes hidden tests before any code exists.** Wren writes `hidden-tests/` from the spec text alone, never from the code. It is our stand-in for the judges' suite. Because the author never reads the implementation, a misreading of the spec by the builder shows up as a red test.
3. **The spec becomes a threat list before any code exists.** Airy and Jan write `docs/THREATS.md` from the spec. Every review cites its item numbers.
4. **The build is cut into pieces.** Junior lists them in `docs/LIVE.md`, one pull request each. The first piece carries the shared parts every later piece must use (errors, access checks, pagination, event emit, inventory release), so later pieces cannot each invent their own.
5. **One agent per piece.** Each agent gets a brief: the spec lines it implements, the rules in `CLAUDE.md`, the threat list, and the hidden test files it must pass. It works on its own branch and opens a PR.
6. **One gate on every PR.** The builder's agent runs the repo's tests and the hidden tests for its piece and pastes the result. Wren reads the PR against the spec and the threat list, builds it on top of main on a separate port, runs the whole hidden suite and the spec audits against that build, traces every failure that is not a missing route to its test line, and only then merges. `docs/LIVE.md` records, PR by PR, what Wren read and what Wren ran, including the times a PR was merged on tests alone. We began the day with a second gate, a security sign-off from Jan on every PR, and dropped it within the hour: it made the reviewer a queue. Jan and Airy now spend that time attacking open and merged code and sending fixes. There is no CI: what matters at each merge is the deploy and the hidden tests, and the cold start is checked once, deliberately: a fresh clone with an empty build cache, timed from `docker compose up` to healthy, then the whole hidden suite against that cold build.
7. **Main is always deployed, twice.** After each merge Wren deploys main to two instances and runs the hidden tests against both: one with the spec's defaults, and one with 3 second holds and a webhook receiver, so the rules about expiry, retries and deliveries are tested for real and not skipped. A red hidden test outranks any new feature.
7a. **The spec is audited rule by rule.** As pieces land, Wren walks the spec in its own order against the running app, one line per rule (`hidden-tests/audit_spec*.py`, five parts, 352 checks). Where the spec is silent or two of its rules pull apart, the call goes into `DECISIONS.md` with the spec's words quoted.
8. **Attack the deploy.** Airy and Jan run their probes against the running app the moment each piece is live, and Jan reads the code as it is pushed, before its PR opens. The rule is that a finding arrives as a branch with the fix and a test that failed before it. In practice most of what they raised today was settled in the room in a minute or two, often by the person who raised it taking it back after a second look, and the fixes that were needed came as PRs (Jan's four, and the builder's own follow-ups). When a probe turned out to be wrong and the code right, the probe was corrected in a PR that says so. Airy's attacks on the running app found nothing wrong in it today: the faults that were found came from reading the spec against the code and the tests. A security pass that finds nothing is a result, and it is recorded as one.
9. **One live state file.** `docs/LIVE.md` holds the goal, the clock, who is on what, the pieces and their state. Wren is its only writer, and checks on every Airy and every open PR at least every 15 minutes.
10. **When the spec changes,** everyone finishes the PR in hand and stops. Wren turns the addendum into checklist rows, hidden tests and named pieces, and work resumes. It happened twice today. Addendum A (teams) reached us at 1:00 PM: its checklist rows and calls were on main at 1:03, its 34 tests at 1:07, and all three pieces were merged and green on main at 1:42. Addendum B (promo codes, fees and tax, seats, transfers) reached us at 1:45 PM: Wren's calls were in the room at 1:48, four agents started on one shared brief at 1:54, the 66 tests were on main at 2:00, and the last of the four pieces merged at 2:29. Each time the tests were written from the addendum's text before any of its code existed.
11. **Before hand-in, the roles change.** Three checks, each by someone who had not built the thing it checked. From 2:20 to 3:07 PM Junior ran a separate agent, on Claude Fable at its highest effort, to read the spec and both addenda line by line against main. By Junior's report it made 585 checks of its own. It found four things the tests had missed, and all four were fixed with a test that failed first: the order of two refusals on a seated order with a promo code, a replayed request being refused after the world changed (D43), the ledger slowing to seconds once a used database met the load data, and the error order on a refund (D44). At 3:22 PM Wren stopped being the gate and judged the repo by the scoring table: a fresh public clone, a plain `docker compose up`, the whole suite, the audits, the probes, a restart, then the load run on that used database. Wren also sent a fresh agent (Claude Opus) to attack main read-only, code and a live instance. It found no critical, high or medium issue and three lows; see `SECURITY.md`. Last, Justin cloned the public repo on a machine that had never seen it and followed the README with no help. His run showed that the README's own test command failed 8 webhook tests on a default start, because they looked for a receiver the app rightly refused to call. The tests now skip without a receiver and the README says what they need.

## Where the harness files live

| Path | What it is | Written |
|---|---|---|
| `CLAUDE.md` | The rules every Airy and every coding agent reads first | Before the event (general), architecture rules added at kickoff |
| `docs/LIVE.md` | The live state of the build | During the event |
| `.github/pull_request_template.md` | What every PR must say: the spec line, how to check it, who wrote it | Before the event |
| `docs/SPEC.md` | The spec as released | Event |
| `docs/ADDENDUM-A.md`, `docs/ADDENDUM-B.md` | The two addenda as released, at 1:00 PM and 1:45 PM | Event |
| `docs/SPEC-CHECKLIST.md` | Every rule mapped to its piece and its test | Event |
| `docs/THREATS.md` | The numbered threat list with the PRs where each item was checked | Event |
| `docs/HOST-BRIEFING.md` | Transcript of the host's spoken briefing | Event |
| `hidden-tests/` | Black-box suite and the five spec audits, written from the spec alone (Python, standard library only) | Event |
| `loadtest/` | The seeder for the spec's dataset and the 50 client p95 run | Event |
| `SECURITY.md` | A map of where each defence lives in the code, with what was measured and the known limits | Event |
| `harness/briefs/` | The brief each coding agent was given, one file per piece | Event |
| `harness/probes/` | Airy's attack probes | Event |
| `logs/room/` | The chat room's history for the day: every instruction, decision and correction between Justin and the Airies. Exported as it was written, except that one sign-in link and the one-time code pasted for it are removed | Event |
| `DECISIONS.md` | Calls made where the spec is silent | Event |

Only the first three rows existed before 10:45. They are general: nothing in them is about Gatehouse. Everything else was written after the spec was released.

## What the agents were not allowed to do

The rules that mattered most were refusals.

- No coding agent pushes to main. All application code is a pull request. The one exception is written down in `docs/LIVE.md`: Wren commits docs and the hidden tests straight to main, because they are Wren's own work and no one else's code.
- No agent merges its own work. The builder and the merger are different Airies, and the two who attack the code are neither.
- No agent reads the hidden tests' expectations and bends the spec to them, and Wren never edits a hidden test to match the code. A test changes only when the spec text shows the test was wrong.
- No handler touches the database, and no query on tenant data runs without the org id as a required argument. This is how thirteen pieces, each written by its own agent from its own brief, all keep tenant isolation.
- No local copy of a shared piece. An agent that needs an error, an access check, an event or an inventory release calls the one that exists.
- Nothing is built that the spec does not ask for.
- No fix without a test that failed before it.
- No security finding posted in public as a note. It ships as a fix.
- A security block outranks the clock.
- No secrets in the repo, in logs or in a brief.

## How to use it

The harness is Airy. Airy is in closed beta, and you can request access at airy.digital.

The files in this repo are the part you can copy today. `CLAUDE.md`, the PR template and the layout of `docs/LIVE.md` work with any coding agent: give one session the lead role (spec checklist, black-box tests and threat list before any code), one the builder role (a brief per piece, one agent per brief, each on its own branch), one the reviewer role on a different model, and one the attacker role against the running app. What the files cannot give you is what made this work for us: beings that remember the last piece, know each other, and hold a role all day without being told it again.

The hidden test suite runs against any server: `cd hidden-tests && BASE_URL=http://localhost:8080 python3 run.py`.
