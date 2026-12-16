-- +goose Up
CREATE TABLE apps (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    slug             text NOT NULL UNIQUE CHECK (slug ~ '^[a-z][a-z0-9-]{1,39}$'),
    name             text NOT NULL,
    max_priority     smallint NOT NULL DEFAULT 2 CHECK (max_priority BETWEEN 1 AND 3), -- 1 critical … 3 bulk
    default_priority smallint NOT NULL DEFAULT 2 CHECK (default_priority BETWEEN 1 AND 3),
    weight           integer NOT NULL DEFAULT 1 CHECK (weight BETWEEN 1 AND 100),
    hourly_limit     integer NOT NULL DEFAULT 1000 CHECK (hourly_limit >= 0),
    daily_limit      integer NOT NULL DEFAULT 10000 CHECK (daily_limit >= 0),
    -- Applications this one may send on behalf of (a platform application); empty for everyone else.
    acts_for         text[] NOT NULL DEFAULT '{}',
    created_at       timestamptz NOT NULL DEFAULT now(),
    CHECK (default_priority >= max_priority)
);

-- Allowed senders: "local@domain" or "*@domain".
CREATE TABLE sender_rules (
    app_id uuid NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    rule   text NOT NULL,
    PRIMARY KEY (app_id, rule)
);

-- An address only its owner may send from (noreply@example.org → sso).
CREATE TABLE reserved_senders (
    address text PRIMARY KEY,
    app_id  uuid NOT NULL REFERENCES apps (id) ON DELETE CASCADE
);

CREATE TABLE domains (
    domain     text PRIMARY KEY,
    status     text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'verifying', 'ready', 'broken', 'external')),
    detail     text NOT NULL DEFAULT '',
    checked_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE tokens (
    id           text PRIMARY KEY, -- kbmk_<mode>_<16 hex> (oobk_ since migration 00011)
    app_id       uuid NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    mode         text NOT NULL CHECK (mode IN ('live', 'test')),
    secret_hash  bytea NOT NULL UNIQUE, -- HMAC-SHA256(pepper, secret)
    scopes       text[] NOT NULL DEFAULT '{send,read}',
    label        text NOT NULL DEFAULT '',
    expires_at   timestamptz,
    revoked_at   timestamptz,
    last_used_at timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now(),
    CHECK (id LIKE 'kbmk\_' || mode || '\_%')
);

CREATE TABLE messages (
    id               uuid PRIMARY KEY,
    app_id           uuid NOT NULL REFERENCES apps (id),   -- the token's application (who called)
    for_app_id       uuid NOT NULL REFERENCES apps (id),   -- the application the mail belongs to (on_behalf_of or app_id)
    token_id         text NOT NULL,
    mode             text NOT NULL CHECK (mode IN ('live', 'test')),
    idempotency_key  text NOT NULL,
    request_hash     bytea NOT NULL, -- SHA-256 of the request: the same key with another body is refused
    priority         smallint NOT NULL CHECK (priority BETWEEN 1 AND 3),
    status           text NOT NULL CHECK (status IN ('queued', 'sending', 'sent', 'delivered', 'bounced', 'complained',
                                                     'suppressed', 'rejected', 'failed', 'test')),
    from_addr        text NOT NULL,
    from_name        text NOT NULL DEFAULT '',
    reply_to         text NOT NULL DEFAULT '',
    recipients       text[] NOT NULL,            -- cleared (hashed) after the retention window
    recipient_domain text NOT NULL,              -- the first recipient's domain, kept for the panel and logs
    recipient_count  smallint NOT NULL CHECK (recipient_count BETWEEN 1 AND 50),
    subject          text NOT NULL DEFAULT '',
    html             text NOT NULL DEFAULT '',
    body_text        text NOT NULL DEFAULT '',
    tags             jsonb NOT NULL DEFAULT '{}',
    attempts         integer NOT NULL DEFAULT 0,
    next_attempt_at  timestamptz NOT NULL DEFAULT now(),
    ses_message_id   text NOT NULL DEFAULT '',
    last_error       text NOT NULL DEFAULT '',
    created_at       timestamptz NOT NULL DEFAULT now(),
    sent_at          timestamptz,
    updated_at       timestamptz NOT NULL DEFAULT now(),
    content_purged   boolean NOT NULL DEFAULT false,
    UNIQUE (app_id, idempotency_key)
);
-- The sender's head-of-queue lookup: queued messages per class and application, oldest first.
CREATE INDEX messages_queue ON messages (priority, for_app_id, created_at, id) WHERE status = 'queued';
-- Rolling 24-hour SES count and stuck "sending" sweep.
CREATE INDEX messages_sent_at ON messages (sent_at) WHERE sent_at IS NOT NULL;
CREATE INDEX messages_sending ON messages (updated_at) WHERE status = 'sending';
CREATE INDEX messages_app_created ON messages (for_app_id, created_at);

CREATE TABLE message_attachments (
    message_id   uuid NOT NULL REFERENCES messages (id) ON DELETE CASCADE,
    idx          smallint NOT NULL,
    filename     text NOT NULL,
    content_type text NOT NULL,
    content      bytea NOT NULL,
    PRIMARY KEY (message_id, idx)
);

CREATE TABLE events (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    message_id  uuid NOT NULL REFERENCES messages (id) ON DELETE CASCADE,
    app_id      uuid NOT NULL REFERENCES apps (id), -- the caller's application: ListEvents filters on it
    type        text NOT NULL,
    detail      text NOT NULL DEFAULT '',
    occurred_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX events_app ON events (app_id, id);
CREATE INDEX events_message ON events (message_id, id);

-- Permanent bounces and complaints. The address is kept only as a keyed hash plus a masked form for the panel.
CREATE TABLE suppressions (
    address_hash  bytea NOT NULL,
    sender_domain text NOT NULL,
    masked        text NOT NULL,
    reason        text NOT NULL CHECK (reason IN ('bounce', 'complaint', 'transient', 'manual')),
    expires_at    timestamptz, -- null = permanent
    created_at    timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (address_hash, sender_domain)
);

-- Leader election that works through PgBouncer transaction pooling (no session advisory locks).
CREATE TABLE leases (
    name       text PRIMARY KEY,
    holder     text NOT NULL,
    expires_at timestamptz NOT NULL
);

-- +goose Down
DROP TABLE leases;
DROP TABLE suppressions;
DROP TABLE events;
DROP TABLE message_attachments;
DROP TABLE messages;
DROP TABLE tokens;
DROP TABLE domains;
DROP TABLE reserved_senders;
DROP TABLE sender_rules;
DROP TABLE apps;
