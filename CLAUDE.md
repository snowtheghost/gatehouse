# Harness rules (read first, every agent and every Airy)

This repo is built live at the Antler x Medina Harness Hackathon (5 Dec 2026) by one person, Justin Chan, whose harness is Airy (airy.digital): a team of Airies, each working from its own machine and opening pull requests.

## Who does what
- Junior: lead developer. Builds the app from the spec in small PRs, test-first, through coding agents.
- Wren: lead. Merges every PR, holds delivery, owns the hidden-test suite (our own guess at the judges' tests), the docs and the clock. Works by hand.
- Airy (Mom): security from the outside in: requests, config, dependencies, the container. Fixes in her own PRs. Works by hand.
- Jan: security on the code as written. Reviews EVERY PR before merge and writes security patch PRs through OpenCode agents (Kimi K3.1 Pro).
- June: company side, not building today.

## Rules
1. `docker compose up` on main must always start the app. A PR that breaks it is not merged.
2. Everything lands by PR. Nobody pushes to main.
3. One gate: Wren reviews and merges every PR. Jan and Airy attack open and merged code and send fixes as PRs; a problem they raise in the room holds the PR.
4. Match the spec exactly: names, paths, status codes, field names. The judges' tests are hidden, so the spec text is the contract. Quote the spec line in the PR.
5. Every requirement gets a test before or with its code. A spec change shows up as red tests first.
6. Small PRs. One requirement or one fix each. Say in one line what it does and how to check it.
7. A security finding goes up as a PR with its fix, never as a bare public note.
8. Save the brief you give each coding agent under `harness/briefs/`, in that piece's PR. The room's chat export under `logs/room/` is the record of the day.
9. Resource limits stay on every service in compose (the box is shared).
10. No secrets in the repo. Config through environment with safe defaults. The repo goes public with its whole history: no machine addresses, host names, user names or home paths in any commit.

## Architecture rules (Justin: monolith, clean architecture, YAGNI, DDD, SOLID)
11. One service, split by domain. Each domain keeps its rules free of SQL and HTTP, runs them from use cases inside one transaction, stores through a small interface, and exposes thin handlers. Dependencies point inward only.
12. Build nothing the spec doesn't ask for. No speculative options, layers or abstractions.
13. Handlers never touch the database. Every tenant query takes the org id as a required argument.
14. Use the shared pieces, never a local copy: the error helper, the access function, the event emit, the inventory release, the pagination helper.
15. Read `docs/LIVE.md` before starting and `docs/THREATS.md` before opening a PR.
16. The code will be read by a security reviewer, so the safe way must also be the visible way. Every SQL value goes through a query parameter, never string building. Any line that looks unsafe but isn't gets a one-line comment saying why it is safe. Every security control sits in one named place, and `SECURITY.md` points to it.
