-- Addendum B (piece B2): promo codes and their redemptions.
--
-- code is stored upper case, so the unique index (event_id, code) is the one rule that makes
-- a code unique within its event without regard to case: two creates of one code at the same
-- moment cannot both pass it (409 promo_code_taken), with no check-then-insert race.
-- ticket_type_ids: empty means every ticket type of the event. The ids are checked against the
-- event at create; ticket types are never deleted or moved, so they stay valid.
CREATE TABLE promo_codes (
    seq             bigserial   NOT NULL UNIQUE,
    id              text        PRIMARY KEY,
    org_id          text        NOT NULL REFERENCES orgs (id),
    event_id        text        NOT NULL REFERENCES events (id),
    code            text        NOT NULL CHECK (code ~ '^[A-Z0-9-]{4,32}$'),
    discount_type   text        NOT NULL CHECK (discount_type IN ('percent', 'amount')),
    discount_value  bigint      NOT NULL CHECK (discount_value >= 1 AND (discount_type = 'amount' OR discount_value <= 100)),
    max_redemptions bigint      CHECK (max_redemptions >= 1),  -- null: unlimited
    ticket_type_ids text[]      NOT NULL DEFAULT '{}',
    starts_at       timestamptz,
    ends_at         timestamptz,
    active          boolean     NOT NULL DEFAULT true,
    created_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (event_id, code),
    CHECK (starts_at IS NULL OR ends_at IS NULL OR ends_at > starts_at)
);
CREATE INDEX promo_codes_event_idx ON promo_codes (org_id, event_id, seq);

-- One row per redemption: a code's redemptions are the count of its rows. A row is inserted
-- when an order with the code is created (under the promo row lock, after the ticket type
-- locks) and deleted when that order expires or is cancelled before it is paid. A refund
-- never deletes it. The primary key is the last line of defence for "a user must never
-- redeem a code twice"; order_id UNIQUE: one code per order.
CREATE TABLE promo_redemptions (
    promo_id   text        NOT NULL REFERENCES promo_codes (id),
    user_id    text        NOT NULL REFERENCES users (id),
    order_id   text        NOT NULL UNIQUE REFERENCES orders (id),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (promo_id, user_id)
);
