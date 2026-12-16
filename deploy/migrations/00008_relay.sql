-- +goose Up
-- SMTP relay (a mail server's outgoing human mail): the message goes to SES byte for byte during the SMTP transaction and is
-- never stored; the row keeps only what an application message keeps after its content window (no subject, no body).
ALTER TABLE messages ADD COLUMN kind text NOT NULL DEFAULT 'app' CHECK (kind IN ('app', 'relay'));

-- Token buckets shared by every replica (one UPDATE per take: safe under PgBouncer transaction pooling). "relay" holds
-- the relay's share of the SES account rate, in recipients per second, so a Bcc burst cannot eat the applications' share.
CREATE TABLE rate_buckets (
    name       text PRIMARY KEY,
    tokens     double precision NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO rate_buckets (name, tokens) VALUES ('relay', 0);

-- +goose Down
DROP TABLE rate_buckets;
ALTER TABLE messages DROP COLUMN kind;
