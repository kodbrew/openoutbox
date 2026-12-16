-- +goose Up
-- Allow-listed extra headers (List-Unsubscribe …) and the per-message suppression bypass (critical mail only).
ALTER TABLE messages ADD COLUMN headers jsonb NOT NULL DEFAULT '{}';
ALTER TABLE messages ADD COLUMN bypass_suppression boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE messages DROP COLUMN bypass_suppression;
ALTER TABLE messages DROP COLUMN headers;
