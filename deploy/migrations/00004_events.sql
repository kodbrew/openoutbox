-- +goose Up
-- SES delivery events: deduplication of at-least-once SQS deliveries, transient bounce counting, reputation stop.
CREATE TABLE ses_events_seen (
    id      text PRIMARY KEY,
    seen_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ses_events_seen_at ON ses_events_seen (seen_at);

CREATE TABLE transient_bounces (
    address_hash  bytea NOT NULL,
    sender_domain text NOT NULL,
    count         integer NOT NULL DEFAULT 0,
    last_at       timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (address_hash, sender_domain)
);

-- Reputation stop: an application over the bounce / complaint threshold stops sending everything but CRITICAL until
-- an operator resets it.
ALTER TABLE apps ADD COLUMN reputation_paused boolean NOT NULL DEFAULT false;
ALTER TABLE apps ADD COLUMN reputation_reason text NOT NULL DEFAULT '';
ALTER TABLE apps ADD COLUMN reputation_paused_at timestamptz;
-- At most one automatic resume per application in 7 days; a repeat stop after it waits for an operator.
ALTER TABLE apps ADD COLUMN reputation_auto_resumed_at timestamptz;

CREATE INDEX messages_ses_id ON messages (ses_message_id) WHERE ses_message_id <> '';

-- +goose Down
DROP INDEX messages_ses_id;
ALTER TABLE apps DROP COLUMN reputation_auto_resumed_at;
ALTER TABLE apps DROP COLUMN reputation_paused_at;
ALTER TABLE apps DROP COLUMN reputation_reason;
ALTER TABLE apps DROP COLUMN reputation_paused;
DROP TABLE transient_bounces;
DROP TABLE ses_events_seen;
