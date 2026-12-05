-- Addendum B (piece B3): reserved seats.
--
-- A seated ticket type sells named seats instead of a count. Its quantity is the number of
-- seats, and its sold and held counters stay exactly the number of sold and held seats:
-- every seat change happens while the ticket type's row is locked (events.LockTicketTypes),
-- the same lock every counter change takes, so a seat can never be held or sold twice and
-- needs no lock of its own.
ALTER TABLE ticket_types ADD COLUMN seated boolean NOT NULL DEFAULT false;

CREATE TABLE seats (
    ticket_type_id text    NOT NULL REFERENCES ticket_types (id),
    seq            integer NOT NULL,                 -- 1-based position in the created list: the seat map's order
    label          text    NOT NULL,                 -- as created; shown everywhere
    label_lower    text    NOT NULL GENERATED ALWAYS AS (lower(label)) STORED,  -- orders match labels ignoring case
    status         text    NOT NULL DEFAULT 'available' CHECK (status IN ('available', 'held', 'sold')),
    order_id       text    REFERENCES orders (id),   -- the pending (held) or paid (sold) order; null when available
    PRIMARY KEY (ticket_type_id, seq),
    CONSTRAINT seats_tt_label_key UNIQUE (ticket_type_id, label_lower),
    CONSTRAINT seats_order_iff_taken CHECK ((status = 'available') = (order_id IS NULL))
);
CREATE INDEX seats_order_idx ON seats (order_id) WHERE order_id IS NOT NULL;

-- The seat a ticket is for (the label as created); null for unseated ticket types.
ALTER TABLE tickets ADD COLUMN seat text;
