-- Addendum B (piece B4): ticket transfers.
--
-- transfer_count is how many times the ticket has changed hands. A transfer adds 1 to it
-- under the ticket's row lock (orders.Service.Transfer); the CHECK is the last line of
-- defence for "A ticket can be transferred at most 3 times".
ALTER TABLE tickets ADD COLUMN transfer_count integer NOT NULL DEFAULT 0
    CONSTRAINT tickets_transfer_count_check CHECK (transfer_count BETWEEN 0 AND 3);
