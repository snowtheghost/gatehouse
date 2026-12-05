-- Addendum A (piece T3): who a webhook belongs to.
--
-- lead_user_id is the lead who created the webhook, or NULL when an org owner did (and for
-- every webhook made before teams existed). NULL receives everything, as before. A lead's
-- webhook receives an event only if that user leads the event's team when the event fires
-- (webhooks.PG.SubscribedIDs); it is kept when they stop leading, and receives nothing then.
-- users, not memberships: leaving a team or the org must not delete or block the webhook.
ALTER TABLE webhooks ADD COLUMN lead_user_id text REFERENCES users (id);
