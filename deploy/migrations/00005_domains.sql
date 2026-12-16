-- +goose Up
-- Domain automation. sender_zones: the zones an application may register senders in through DomainService
-- (a platform application: its customers' domains). A domain's DKIM tokens and timestamps of its checks.
ALTER TABLE apps ADD COLUMN sender_zones text[] NOT NULL DEFAULT '{}';
ALTER TABLE domains ADD COLUMN dkim_tokens text[] NOT NULL DEFAULT '{}';
ALTER TABLE domains ADD COLUMN ready_since timestamptz;
ALTER TABLE domains ADD COLUMN next_check_at timestamptz NOT NULL DEFAULT now();
CREATE INDEX domains_next_check ON domains (next_check_at);

-- +goose Down
DROP INDEX domains_next_check;
ALTER TABLE domains DROP COLUMN next_check_at;
ALTER TABLE domains DROP COLUMN ready_since;
ALTER TABLE domains DROP COLUMN dkim_tokens;
ALTER TABLE apps DROP COLUMN sender_zones;
