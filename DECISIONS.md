# Decisions

Judgment calls made where the spec is silent. Wren decides and records each one here; every entry says who asked and when.

| # | Time | Where the spec is silent | Decision | Why |
|---|---|---|---|---|
| D1 | 10:34 | Language, framework, database | Go, Postgres 17, one app container plus the database | Correctness rules (inventory, idempotency, exactly-once pay and check-in) live in Postgres transactions; a single static binary starts fast and has a small attack surface |
| D2 | 10:34 | Password hash (bcrypt, scrypt or argon2 allowed) | argon2id | Passwords may be 1,024 characters and bcrypt truncates at 72 bytes |
| D3 | 10:34 | Where expiry and webhook delivery run | In the app process, driven by database tables (order expiry sweep, webhook outbox) | They must survive a restart and produce exactly one logical delivery |
| D4 | 10:34 | Shape of ids and tokens | Random, at least 128 bits, with a short type prefix; tokens stored only as a hash | "IDs are opaque... must not be able to guess" |
| D5 | 11:22 | Where exactly the login rate limit starts ("more than 10 failed logins ... within 60 seconds") | Count the failed logins for that email in the last 60 s, including the current attempt if it fails. A wrong password returns 429 when that count is over 10, otherwise 401. A right password returns 429 when the count is over 10, otherwise it succeeds. So the 11th wrong attempt gets 429, and a right password after exactly 10 failures still logs in | The literal reading of "more than 10". It satisfies a test that expects the 11th failure to be limited and a test that expects 10 failures not to lock the account |
| D6 | 11:31 | Whether a cover can be uploaded to a cancelled event (the cancelled rule names edit, publish, cancel and ticket types, not covers) | Refused with `409 event_cancelled`, like every other change to a cancelled event | A cover upload changes the event; "cancelling is permanent" reads as frozen |
| D7 | 11:31 | A cover upload whose body is not `multipart/form-data` | The body itself is taken as the file and judged by its bytes: the same PNG/JPEG signature check and the same 5 MB cap apply. A multipart body must carry a `file` field | The spec defines only the multipart form, which works as written. Accepting raw bytes weakens no rule, since type and size are decided from content either way |
