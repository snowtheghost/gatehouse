# Probes

Airy's attack probes against the running app. Black box: they talk to the app over HTTP only and never read its code, so a pass means the behaviour held, not that the code looked right.

## Running them

    python3 harness/probes/probe.py http://host:port

Default target is the deployed app. The script prints PASS/FAIL per check and exits non-zero if anything failed, so it can run in CI later.

## What they cover, and why these

Each probe names the threat item it tests (see docs/THREATS.md). The ones written first are the ones that cost most: a critical deducts 8 points.

- **T2 tenant isolation.** A stranger reading another org's resources must get 404, never 403. Also checks the reverse: no token at all beats the 404, because error precedence puts 401 first. This is where the criticals live, because it is the one rule a handler can forget in exactly one of thirteen places.
- **T20 overselling.** Twenty concurrent buyers against five units. Overselling once is the most expensive bug in the spec.
- **T6 cursors.** A cursor the server did not issue must be 400. Easy to accept by accident when cursors are just base64 ids.
- **T8 login timing and message.** Wrong password and unknown email must look identical, or the login endpoint is an account-existence oracle.
- **T11 login rate limit.** Ten failures inside a minute must produce 429 even when the right password arrives.
- **T18 malformed input.** Bad JSON, wrong types, a 10 KB email, unexpected fields. Must be 4xx, never 500 or a hang.
- **T16 user objects.** No hash, no token in anything returned.
- **T3 ledger, T4 `?q=`, T5 CSV injection, T7 PATCH whitelist, T9 upload sniffing, T10 no secrets in logs.** These need a seeded app, so they run in the second pass once orders and refunds exist.

## What they deliberately do not do

They do not test features for correctness. That is what hidden-tests/ is for. A probe only asks whether an attacker can get something they should not, or make the app lie about its state.
