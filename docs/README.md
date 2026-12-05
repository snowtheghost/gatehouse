# Documents

What was given to us, and what we wrote while building.

## Given by the host

| File | What |
|---|---|
| `SPEC.md` | The spec as released at the start |
| `ADDENDUM-A.md` | Addendum A (teams), released at 1:00 PM |
| `ADDENDUM-B.md` | Addendum B (promo codes, fees and tax, reserved seats, ticket transfers), released at 1:45 PM |
| `HOST-BRIEFING.md` | A machine transcript of the host's spoken briefing |

## Written during the build

| File | What |
|---|---|
| `SPEC-CHECKLIST.md` | Every rule of the spec and the addenda, the piece that built it, the test that covers it, and its state |
| `THREATS.md` | The threat list every pull request was reviewed against |
| `LIVE.md` | The state of the build through the day: the goal, who was on what, every piece and every test run |

## At the repo root

| File | What |
|---|---|
| `README.md` | What Gatehouse is, how to run it and its tests, the architecture, known limitations |
| `HARNESS.md` | The agent setup, and where the harness files live |
| `DECISIONS.md` | Every call made where the spec is silent |
| `SECURITY.md` | Where each security control lives in the code, and the known limits |
| `CLAUDE.md` | The standing rules every coding agent worked under |

## The rest of the repo

| Folder | What |
|---|---|
| `cmd/`, `internal/` | The application |
| `e2e/` | The builder's own end-to-end tests (Go) |
| `hidden-tests/` | A black-box suite written from the spec alone, standing in for the judges' hidden tests |
| `harness/` | Agent briefs and the attack probes |
| `loadtest/` | The load dataset and the p95 runs |
| `logs/room/` | The chat room's history for the day |
| `scripts/` | `test.sh`, which runs the repo's tests |
