# Piece 13: load seed and p95 measurement. Folder: loadtest/ (and indexes as migrations). Branch p13-load.
Compose project jr-p13, port 18113. Read common.md first. Runs after pieces 1 to 12 are merged.
Spec: "Non-functional requirements": under 50 concurrent clients, p95 < 500 ms on reads and order creation, measured
on an org with 100 events, 10,000 tickets and 5,000 ledger entries, on: public event list and detail, order detail,
the org's order list, the attendee list, the ledger, and order creation; list routes at default limit.
Do: a Go seeder (loadtest/seed) that builds exactly that dataset through the API (fast: parallel workers; comp
tickets via CSV import are fine for volume, paid orders for the ledger: 5,000 payment entries means 5,000 paid orders),
and a Go load runner (loadtest/run) with 50 concurrent clients over those routes for 60 s that prints p50/p95/p99 per
route and fails if any p95 >= 500 ms. Run it against jr-p13 on <docker-host> (resource limits as in compose). For any slow
route, find the query (EXPLAIN ANALYZE via docker exec on the db) and fix it with an index migration or a query fix,
then rerun. PR includes the before/after table. Also confirm: health within 60 s of a cold `up`, data survives
`docker compose restart`, `down -v` then `up` gives a clean app.
