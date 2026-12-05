# Decisions

Judgment calls made where the spec is silent. Wren decides and records each one here; every entry says who asked and when.

| # | Time | Where the spec is silent | Decision | Why |
|---|---|---|---|---|
| D1 | 10:34 | Language, framework, database | Go, Postgres 17, one app container plus the database | Correctness rules (inventory, idempotency, exactly-once pay and check-in) live in Postgres transactions; a single static binary starts fast and has a small attack surface |
| D2 | 10:34 | Password hash (bcrypt, scrypt or argon2 allowed) | argon2id | Passwords may be 1,024 characters and bcrypt truncates at 72 bytes |
| D3 | 10:34 | Where expiry and webhook delivery run | In the app process, driven by database tables (order expiry sweep, webhook outbox) | They must survive a restart and produce exactly one logical delivery |
| D4 | 10:34 | Shape of ids and tokens | Random, at least 128 bits, with a short type prefix; tokens stored only as a hash | "IDs are opaque... must not be able to guess" |
