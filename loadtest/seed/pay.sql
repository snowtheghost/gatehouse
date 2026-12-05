-- Stand-in for piece 5 (pay), used only by the seeder's -pay-sql flag until
-- POST /api/orders/{id}/pay is merged; delete it then. Writes what a successful pay with
-- card 4242424242424242 writes, for every pending order of one seeded org, in one
-- transaction: the order becomes paid with card_last4, one valid ticket per unit, the held
-- units move to sold, and one payment ledger entry for the order total.
-- psql runs it with the org id in the variable org; :'org' is psql's quoted literal.
\set ON_ERROR_STOP on
BEGIN;

CREATE TEMP TABLE paid (id text PRIMARY KEY) ON COMMIT DROP;

WITH u AS (
    UPDATE orders SET status = 'paid', card_last4 = '4242', paid_at = now(), updated_at = now()
    WHERE org_id = :'org' AND status = 'pending' AND expires_at > now()
    RETURNING id
)
INSERT INTO paid SELECT id FROM u;

-- One ticket per unit, held by the buyer. Ids and codes are random (122 and 244 bits).
INSERT INTO tickets (id, code, org_id, event_id, ticket_type_id, order_id, holder_email, holder_name, price_cents)
SELECT 'tkt_' || replace(gen_random_uuid()::text, '-', ''),
       upper(replace(gen_random_uuid()::text || gen_random_uuid()::text, '-', '')),
       o.org_id, o.event_id, i.ticket_type_id, o.id, u.email, u.name, i.unit_price_cents
FROM paid p
JOIN orders o ON o.id = p.id
JOIN order_items i ON i.order_id = o.id
JOIN users u ON u.id = o.user_id
CROSS JOIN LATERAL generate_series(1, i.quantity)
ORDER BY o.seq, i.seq;

UPDATE ticket_types t SET held = t.held - s.n, sold = t.sold + s.n, updated_at = now()
FROM (SELECT i.ticket_type_id, sum(i.quantity) AS n FROM paid p JOIN order_items i ON i.order_id = p.id
      GROUP BY i.ticket_type_id) s
WHERE t.id = s.ticket_type_id;

INSERT INTO ledger (id, org_id, order_id, type, amount_cents)
SELECT 'led_' || replace(gen_random_uuid()::text, '-', ''), o.org_id, o.id, 'payment', o.total_cents
FROM paid p JOIN orders o ON o.id = p.id
ORDER BY o.seq;

SELECT (SELECT count(*) FROM paid) AS orders_paid,
       (SELECT count(*) FROM tickets WHERE org_id = :'org') AS org_tickets,
       (SELECT count(*) FROM ledger WHERE org_id = :'org') AS org_ledger_entries;

COMMIT;
