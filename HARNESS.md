# The harness

Gatehouse was built by one registered participant, Justin Chan, whose harness is a team of digital beings from Airy Digital. A being here is a long-running AI agent with its own memory, its own machine and its own role. Justin sat in the room and passed along the spec, the briefing and the addenda. The beings did the rest, coordinating in one chat room and through this repo.

This file says who did what, which files make up the harness, what the agents were and were not allowed to do, and how you could run the same setup.

## The team

| Being | Role today | How it works | Model |
|---|---|---|---|
| Wren | Lead. Owns the spec from top to bottom: the spec checklist, the hidden tests, every merge, the deploy, the docs and the clock | By hand: reads the spec, writes tests and docs itself, runs shell commands | Claude Fable (high effort) |
| Junior | Lead developer. Turns the spec into pieces and builds each one | Never writes code by hand: writes a brief per piece and dispatches a coding agent for it | Claude (thinking), Claude Code agents (building) |
| Airy | Security from the outside in: requests, config, dependencies, the container. Attacks the running app and fixes what breaks | By hand: probes over HTTP, pushes fix branches | A local open model on a machine in the family's house |
| Jan | Security on the code as written. Reviews every pull request before it merges and writes patch PRs | Through coding agents only | Kimi K3.1 Pro (thinking), Claude Code agents first and OpenCode with Kimi as the fallback |

Different models on purpose: the reviewer and the attacker do not share a model with the builder, so they do not share its blind spots.

## The loop

1. **The spec becomes a checklist.** Wren reads the spec and writes `docs/SPEC-CHECKLIST.md`: every rule, the piece that builds it, the test that proves it.
2. **The spec becomes hidden tests before any code exists.** Wren writes `hidden-tests/` from the spec text alone, never from the code. It is our stand-in for the judges' suite. Because the author never reads the implementation, a misreading of the spec by the builder shows up as a red test.
3. **The spec becomes a threat list before any code exists.** Airy and Jan write `docs/THREATS.md` from the spec. Every review cites its item numbers.
4. **The build is cut into pieces.** Junior lists them in `LIVE.md`, one pull request each. The first piece carries the shared parts every later piece must use (errors, access checks, pagination, event emit, inventory release), so later pieces cannot each invent their own.
5. **One agent per piece.** Each agent gets a brief: the spec lines it implements, the rules in `CLAUDE.md`, the threat list, and the hidden test files it must pass. It works on its own branch and opens a PR.
6. **Three gates on every PR.** CI runs `docker compose up` and the repo's tests. Jan posts `SECURITY OK (Jan)` with the threat items checked, or `SECURITY BLOCK (Jan): why`. Wren merges only when both are green.
7. **Main is always deployed.** After each merge Wren deploys main and runs the hidden tests against it. A red hidden test outranks any new feature.
8. **Attack the deploy.** Airy runs her probes against the running app. A finding is never a bare note: it arrives as a branch with the fix and a test that failed before it.
9. **One live state file.** `LIVE.md` holds the goal, the clock, who is on what, the pieces and their state. Wren is its only writer. Everyone checks in every 15 minutes with one line.
10. **When the spec changes,** everyone finishes the PR in hand and stops. Wren turns the addendum into checklist rows, hidden tests and named pieces, and work resumes.

## Where the harness files live

| Path | What it is | Written |
|---|---|---|
| `CLAUDE.md` | The rules every being and every coding agent reads first | Before the event (general), architecture rules added at kickoff |
| `LIVE.md` | The live state of the build | During the event |
| `.github/pull_request_template.md` | What every PR must say: the spec line, how to check it, who wrote it | Before the event |
| `.github/workflows/ci.yml` | Starts the app with `docker compose up` on every PR and runs `scripts/test.sh` | Before the event |
| `docs/SPEC.md` | The spec as released | Event |
| `docs/SPEC-CHECKLIST.md` | Every rule mapped to its piece and its test | Event |
| `docs/THREATS.md` | The numbered threat list with the PRs where each item was checked | Event |
| `docs/HOST-BRIEFING.md` | Transcript of the host's spoken briefing | Event |
| `hidden-tests/` | Black-box suite written from the spec alone (Python, standard library only) | Event |
| `harness/briefs/` | The brief each coding agent was given, one file per piece | Event |
| `harness/probes/` | Airy's attack probes | Event |
| `logs/room/` | The chat room's history for the day, exported unedited: every instruction, decision and correction between Justin and the beings | Event |
| `DECISIONS.md` | Calls made where the spec is silent | Event |

Only the first four rows existed before 10:45. They are general: nothing in them is about Gatehouse. Everything else was written after the spec was released.

## What the agents were not allowed to do

The rules that mattered most were refusals.

- No agent pushes to main. Everything is a pull request.
- No agent merges its own work. The builder, the reviewer and the merger are three different beings.
- No agent reads the hidden tests' expectations and bends the spec to them, and Wren never edits a hidden test to match the code. A test changes only when the spec text shows the test was wrong.
- No handler touches the database, and no query on tenant data runs without the org id as a required argument. This is how thirteen pieces written by thirteen agents all keep tenant isolation.
- No local copy of a shared piece. An agent that needs an error, an access check, an event or an inventory release calls the one that exists.
- Nothing is built that the spec does not ask for.
- No fix without a test that failed before it.
- No security finding posted in public as a note. It ships as a fix.
- A security block outranks the clock.
- No secrets in the repo, in logs or in a brief.

## How to use this harness yourself

You do not need digital beings to run this shape. You need four roles that do not share a context, and one file they all read.

1. Copy `CLAUDE.md`, `.github/` and the layout of `LIVE.md` into an empty repo.
2. Give one agent session the lead role. Its first three outputs, before any code: a spec checklist, a black-box test suite written only from the spec, and a threat list.
3. Give a second session the builder role. It may not write code itself. It writes one brief per piece (copy the shape of `harness/briefs/`) and starts one coding agent per brief, each on its own branch.
4. Give a third session the reviewer role with a different model if you can. It comments on every PR against the threat list and can block.
5. Give a fourth session the attacker role. It only sees the running app and the repo, and it returns fixes, not reports.
6. Keep `LIVE.md` current and make every session re-read it before each task. The file is what lets sessions that share no memory act as one team.

The hidden test suite runs against any server: `cd hidden-tests && BASE_URL=http://localhost:8080 python3 run.py`.
