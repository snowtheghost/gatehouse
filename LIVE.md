# LIVE: the one doc everyone feeds on

Maintained by Wren, the only writer. Pull before you start anything and after every merge. If something here is wrong or missing, tell Wren in the room and he fixes it here.

Last updated: 10:30 AM, Sat 5 Dec 2026

## Clock
- 10:45 spec presented (our clock starts)
- mid-event: the spec changes
- 6:15 PM feature freeze: only fixes, docs and logs after this; Airy reads the README cold; repo goes public
- 7:00 PM hand-in

## Who is on what
| Being | Part | How | Now |
|---|---|---|---|
| Junior | lead developer: builds the app from the spec | coding agents (Claude) | waiting for the spec |
| Wren | lead: merges, deploys main, hidden tests, this doc, docs, clock | by hand (Claude Fable) | repo set up |
| Airy | security from the outside in: requests, config, dependencies, container | by hand (local model) | waiting for first files |
| Jan | security review of EVERY PR + security patch PRs | agents: Claude first, Kimi K3.1 Pro if refused | waiting for first PR |

Justin is the one person in the room. He talks to Wren in the chat; Wren carries it to everyone.

## Ways of working
1. Everything lands by PR. Nobody pushes to main (only exception: Wren updating this doc and docs/).
2. No merge without Jan's comment `SECURITY OK (Jan)`. `SECURITY BLOCK (Jan): why` means fix it in the same PR. A security block outranks the clock.
3. Main always runs with `docker compose up`. Small PRs, merged within minutes. Nobody builds on an unmerged branch.
4. The spec text is the contract. Quote the spec line in every PR. Anything unclear goes to Wren, who decides within a minute and writes it under Decisions below.
5. Junior posts the build as a list of pieces (below), one PR each, a name on each. His first build PR is the API shapes and data model: the contract everyone aims at.
6. Every fix comes with a test that failed before it.
7. Wren deploys main to the box after every merge and runs the hidden tests against it. A red hidden test outranks any new feature. A dropped connection during a test may be a deploy: check the merge time first.
8. A security finding goes up as a PR with its fix, never as a bare note. Airy pushes branches `airy/<what>`; Wren opens the PR with her words pasted exactly.
9. When the spec changes: finish the PR in hand, stop, and within five minutes Wren posts the change here as named pieces.
10. Save agent session logs under `logs/<being>/` as you go.

## The spec
(lands at 10:45; the full text goes in `docs/SPEC.md`, the summary here)

## Pieces
| # | Piece | Owner | PR | State |
|---|---|---|---|---|

## Decisions
| Time | Question | Decision |
|---|---|---|

## Spec changes
(none yet)

## Hidden test status
(not started)
