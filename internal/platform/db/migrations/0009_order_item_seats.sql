-- D37: an order item for a seated line keeps the seats it was for: their labels as created, in
-- seat map order (seats.seq). They are written once, when the order is created or promoted
-- from the waitlist, from the seats rows it just took under the ticket type's lock, and never
-- change: the seats table forgets an order once its seats are freed (expiry, cancel, refund),
-- the item does not. NULL for an unseated line, which then shows no seats key.
ALTER TABLE order_items ADD COLUMN seats text[],
    ADD CONSTRAINT order_items_seats_per_unit CHECK (seats IS NULL OR cardinality(seats) = quantity);
