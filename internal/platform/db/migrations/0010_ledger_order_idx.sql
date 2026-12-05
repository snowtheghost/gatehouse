-- The ledger summary joins each entry to its order (payments.ledgerFrom). With no index on
-- order_id, a nested-loop plan for that join reads every ledger row of the org once per
-- order: seconds per GET /api/orgs/{id}/ledger on the spec's load org (5,000 entries) whenever
-- the planner thinks the org is small, as it does right after a bulk load, before Postgres
-- has analysed the new rows. With the index, each order finds its entries directly.
CREATE INDEX ledger_order_idx ON ledger (order_id);
