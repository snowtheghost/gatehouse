-- Piece 1: the full schema for every entity in the spec.
-- Conventions:
--   * id text: opaque random id (internal/platform/ids). Never a sequence.
--   * seq bigserial: internal, stable oldest-first ordering and pagination cursors. NEVER exposed.
--   * every org-owned row carries org_id (directly or through its parent) so queries scope by org in SQL.
--   * timestamps are timestamptz (UTC in responses).

CREATE TABLE app_secrets (
    name  text PRIMARY KEY,
    value bytea NOT NULL
);

CREATE TABLE users (
    seq           bigserial   NOT NULL UNIQUE,
    id            text        PRIMARY KEY,
    email         text        NOT NULL,          -- stored as given (trimmed)
    name          text        NOT NULL,
    password_hash text        NOT NULL,          -- argon2id, encoded; never leaves the store
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX users_email_lower_key ON users (lower(email));

CREATE TABLE sessions (
    seq        bigserial   NOT NULL UNIQUE,
    token_hash bytea       PRIMARY KEY,          -- sha256 of the bearer token; the token itself is never stored
    user_id    text        NOT NULL REFERENCES users (id),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz
);
CREATE INDEX sessions_user_idx ON sessions (user_id);

-- One row per failed login; the rate limit counts rows in a sliding 60 s window per lower(email).
CREATE TABLE login_failures (
    seq         bigserial   PRIMARY KEY,
    email_lower text        NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX login_failures_email_time_idx ON login_failures (email_lower, created_at);

CREATE TABLE orgs (
    seq        bigserial   NOT NULL UNIQUE,
    id         text        PRIMARY KEY,
    name       text        NOT NULL,
    slug       text        NOT NULL CONSTRAINT orgs_slug_key UNIQUE,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE memberships (
    seq        bigserial   NOT NULL UNIQUE,
    org_id     text        NOT NULL REFERENCES orgs (id),
    user_id    text        NOT NULL REFERENCES users (id),
    role       text        NOT NULL CHECK (role IN ('owner', 'staff')),
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT memberships_pkey PRIMARY KEY (org_id, user_id)
);
CREATE INDEX memberships_user_idx ON memberships (user_id, seq);

CREATE TABLE events (
    seq              bigserial   NOT NULL UNIQUE,
    id               text        PRIMARY KEY,
    org_id           text        NOT NULL REFERENCES orgs (id),
    title            text        NOT NULL,
    description      text        NOT NULL DEFAULT '',
    timezone         text        NOT NULL,       -- IANA name
    starts_at        timestamptz NOT NULL,       -- UTC instant
    ends_at          timestamptz NOT NULL,
    starts_at_local  text        NOT NULL,       -- wall clock as sent, e.g. 2027-03-14T10:00
    ends_at_local    text        NOT NULL,
    status           text        NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'published', 'cancelled')),
    cover            bytea,                      -- image bytes (PNG/JPEG), null when none
    cover_mime       text,
    cover_updated_at timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX events_org_idx ON events (org_id, seq);
CREATE INDEX events_published_idx ON events (seq) WHERE status = 'published';

-- sold and held are kept on the row and only change under SELECT ... FOR UPDATE of this row
-- (see events.LockTicketTypes). remaining = quantity - sold - held.
CREATE TABLE ticket_types (
    seq           bigserial   NOT NULL UNIQUE,
    id            text        PRIMARY KEY,
    event_id      text        NOT NULL REFERENCES events (id),
    name          text        NOT NULL,
    price_cents   bigint      NOT NULL CHECK (price_cents BETWEEN 0 AND 100000000),
    quantity      integer     NOT NULL CHECK (quantity BETWEEN 1 AND 1000000),
    max_per_order integer     NOT NULL DEFAULT 10 CHECK (max_per_order BETWEEN 1 AND 1000),
    sales_start   timestamptz,
    sales_end     timestamptz,
    sold          integer     NOT NULL DEFAULT 0 CHECK (sold >= 0),
    held          integer     NOT NULL DEFAULT 0 CHECK (held >= 0),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT ticket_types_no_oversell CHECK (sold + held <= quantity)  -- last line of defence (T20)
);
CREATE INDEX ticket_types_event_idx ON ticket_types (event_id, seq);

CREATE TABLE orders (
    seq             bigserial   NOT NULL UNIQUE,
    id              text        PRIMARY KEY,
    org_id          text        NOT NULL REFERENCES orgs (id),   -- the event's org, copied at creation
    event_id        text        NOT NULL REFERENCES events (id),
    user_id         text        NOT NULL REFERENCES users (id),  -- the buyer
    status          text        NOT NULL CHECK (status IN ('pending', 'paid', 'cancelled', 'expired', 'partially_refunded', 'refunded')),
    total_cents     bigint      NOT NULL CHECK (total_cents >= 0),
    expires_at      timestamptz,                                  -- end of the hold for pending orders
    card_last4      text,                                         -- never the full number
    idempotency_key text,                                         -- null for waitlist promotions
    paid_at         timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX orders_org_idx ON orders (org_id, seq);
CREATE INDEX orders_user_idx ON orders (user_id, seq);
CREATE INDEX orders_event_idx ON orders (event_id);
CREATE INDEX orders_pending_expiry_idx ON orders (expires_at) WHERE status = 'pending';

CREATE TABLE order_items (
    seq              bigserial NOT NULL UNIQUE,
    order_id         text      NOT NULL REFERENCES orders (id),
    ticket_type_id   text      NOT NULL REFERENCES ticket_types (id),
    quantity         integer   NOT NULL CHECK (quantity > 0),
    unit_price_cents bigint    NOT NULL CHECK (unit_price_cents >= 0),
    PRIMARY KEY (order_id, ticket_type_id)
);
CREATE INDEX order_items_tt_idx ON order_items (ticket_type_id);

CREATE TABLE refunds (
    seq          bigserial   NOT NULL UNIQUE,
    id           text        PRIMARY KEY,
    org_id       text        NOT NULL REFERENCES orgs (id),
    order_id     text        NOT NULL REFERENCES orders (id),
    amount_cents bigint      NOT NULL CHECK (amount_cents >= 0),
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX refunds_order_idx ON refunds (order_id);

CREATE TABLE tickets (
    seq            bigserial   NOT NULL UNIQUE,
    id             text        PRIMARY KEY,
    code           text        NOT NULL CONSTRAINT tickets_code_key UNIQUE,  -- >= 128 random bits; never in webhooks
    org_id         text        NOT NULL REFERENCES orgs (id),
    event_id       text        NOT NULL REFERENCES events (id),
    ticket_type_id text        NOT NULL REFERENCES ticket_types (id),
    order_id       text        REFERENCES orders (id),   -- null for complimentary (CSV-imported) tickets
    holder_email   text        NOT NULL,
    holder_name    text        NOT NULL DEFAULT '',
    status         text        NOT NULL DEFAULT 'valid' CHECK (status IN ('valid', 'void', 'checked_in')),
    price_cents    bigint      NOT NULL CHECK (price_cents >= 0),
    checked_in_at  timestamptz,
    voided_at      timestamptz,
    refund_id      text        REFERENCES refunds (id),  -- set when voided by a refund
    created_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX tickets_order_idx ON tickets (order_id);
CREATE INDEX tickets_event_idx ON tickets (event_id, seq);
CREATE INDEX tickets_holder_email_idx ON tickets (lower(holder_email), seq);

CREATE TABLE waitlist (
    seq            bigserial   PRIMARY KEY,      -- position order: oldest first
    ticket_type_id text        NOT NULL REFERENCES ticket_types (id),
    user_id        text        NOT NULL REFERENCES users (id),
    created_at     timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT waitlist_tt_user_key UNIQUE (ticket_type_id, user_id)
);
CREATE INDEX waitlist_tt_seq_idx ON waitlist (ticket_type_id, seq);

-- Append-only (T3): the trigger below rejects every UPDATE, DELETE and TRUNCATE.
CREATE TABLE ledger (
    seq          bigserial   NOT NULL UNIQUE,
    id           text        PRIMARY KEY,
    org_id       text        NOT NULL REFERENCES orgs (id),
    order_id     text        NOT NULL REFERENCES orders (id),
    refund_id    text        REFERENCES refunds (id),
    type         text        NOT NULL CHECK (type IN ('payment', 'refund')),
    amount_cents bigint      NOT NULL CHECK (amount_cents >= 0),
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ledger_org_idx ON ledger (org_id, seq);

CREATE FUNCTION ledger_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'ledger is append-only';
END
$$;
CREATE TRIGGER ledger_no_update_delete BEFORE UPDATE OR DELETE ON ledger
    FOR EACH ROW EXECUTE FUNCTION ledger_append_only();
CREATE TRIGGER ledger_no_truncate BEFORE TRUNCATE ON ledger
    FOR EACH STATEMENT EXECUTE FUNCTION ledger_append_only();

CREATE TABLE webhooks (
    seq        bigserial   NOT NULL UNIQUE,
    id         text        PRIMARY KEY,
    org_id     text        NOT NULL REFERENCES orgs (id),
    url        text        NOT NULL,
    events     text[]      NOT NULL,
    secret     text        NOT NULL,             -- shown once at creation; needed to sign deliveries
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX webhooks_org_idx ON webhooks (org_id, seq);

-- The outbox: one row per (logical event, subscribed webhook), written inside the
-- transaction of the action that caused it (webhooks.Emit). The unique key makes
-- "exactly one logical delivery per subscribed webhook" hold across retries and restarts.
CREATE TABLE webhook_events (
    seq             bigserial   NOT NULL UNIQUE,
    id              text        PRIMARY KEY,
    event_id        text        NOT NULL,         -- the "id" in the delivered body; same on every retry
    webhook_id      text        NOT NULL REFERENCES webhooks (id) ON DELETE CASCADE,
    org_id          text        NOT NULL REFERENCES orgs (id),
    type            text        NOT NULL,
    payload         bytea       NOT NULL,         -- exact JSON body to send: {"id","type","created_at","data"}
    status          text        NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'delivered', 'failed')),
    attempts        integer     NOT NULL DEFAULT 0,
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    created_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT webhook_events_event_webhook_key UNIQUE (event_id, webhook_id)
);
CREATE INDEX webhook_events_due_idx ON webhook_events (next_attempt_at) WHERE status = 'pending';

CREATE TABLE webhook_deliveries (
    seq              bigserial   NOT NULL UNIQUE,
    id               text        PRIMARY KEY,
    webhook_id       text        NOT NULL REFERENCES webhooks (id) ON DELETE CASCADE,
    webhook_event_id text        NOT NULL REFERENCES webhook_events (id) ON DELETE CASCADE,
    attempt          integer     NOT NULL,
    status_code      integer,                     -- null when there was no response
    created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX webhook_deliveries_webhook_idx ON webhook_deliveries (webhook_id, seq);

CREATE TABLE idempotency_keys (
    seq           bigserial   PRIMARY KEY,
    user_id       text        NOT NULL REFERENCES users (id),
    scope         text        NOT NULL,           -- e.g. "orders", "refunds"
    key           text        NOT NULL,
    request_hash  bytea       NOT NULL,           -- sha256 of the canonical request
    status_code   integer,
    response_body bytea,
    created_at    timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT idempotency_keys_user_scope_key UNIQUE (user_id, scope, key)
);
