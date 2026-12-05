-- Addendum B (piece B1): fees and tax.
--
-- Prices are captured when an order is created and never change afterwards: order_items keep
-- the per-ticket price paid, fee and tax (orders.PriceTicket), the order keeps its sums, and
-- tickets issued at payment copy the item's values. Changing a ticket type's price or fee, or
-- an event's tax rate, touches none of these rows.

ALTER TABLE ticket_types ADD COLUMN fee_cents bigint NOT NULL DEFAULT 0
    CHECK (fee_cents BETWEEN 0 AND 100000000);

ALTER TABLE events ADD COLUMN tax_rate_bps integer NOT NULL DEFAULT 0
    CHECK (tax_rate_bps BETWEEN 0 AND 2500);

-- total_cents = subtotal_cents - discount_cents + fees_cents + tax_cents (orders.NewOrder).
-- Orders made before this migration had no discount, fee or tax: their subtotal is their total.
ALTER TABLE orders
    ADD COLUMN subtotal_cents bigint NOT NULL DEFAULT 0 CHECK (subtotal_cents >= 0),
    ADD COLUMN discount_cents bigint NOT NULL DEFAULT 0 CHECK (discount_cents >= 0),
    ADD COLUMN fees_cents     bigint NOT NULL DEFAULT 0 CHECK (fees_cents >= 0),
    ADD COLUMN tax_cents      bigint NOT NULL DEFAULT 0 CHECK (tax_cents >= 0);
UPDATE orders SET subtotal_cents = total_cents;

-- unit_price_cents stays the ticket type's price (before any discount).
ALTER TABLE order_items
    ADD COLUMN unit_price_paid_cents bigint NOT NULL DEFAULT 0 CHECK (unit_price_paid_cents >= 0),
    ADD COLUMN unit_fee_cents        bigint NOT NULL DEFAULT 0 CHECK (unit_fee_cents >= 0),
    ADD COLUMN unit_tax_cents        bigint NOT NULL DEFAULT 0 CHECK (unit_tax_cents >= 0);
UPDATE order_items SET unit_price_paid_cents = unit_price_cents;

-- tickets.price_cents already holds the price paid for the ticket (shown as price_paid_cents).
-- refunded_cents is 0 until the ticket is void (D27), then what was paid back for it.
ALTER TABLE tickets
    ADD COLUMN fee_cents      bigint NOT NULL DEFAULT 0 CHECK (fee_cents >= 0),
    ADD COLUMN tax_cents      bigint NOT NULL DEFAULT 0 CHECK (tax_cents >= 0),
    ADD COLUMN refunded_cents bigint NOT NULL DEFAULT 0 CHECK (refunded_cents >= 0);
-- Before fees and tax, every void ticket of an order was paid back exactly its price.
UPDATE tickets SET refunded_cents = price_cents WHERE status = 'void';
