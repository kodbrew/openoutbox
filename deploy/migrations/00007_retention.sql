-- +goose Up
-- Retention: set when a message's recipients and reply-to were replaced by their HMACs (30 days).
ALTER TABLE messages ADD COLUMN addresses_reduced boolean NOT NULL DEFAULT false;
CREATE INDEX messages_retention ON messages (created_at) WHERE NOT addresses_reduced OR NOT content_purged;

-- +goose Down
DROP INDEX messages_retention;
ALTER TABLE messages DROP COLUMN addresses_reduced;
