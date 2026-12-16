-- +goose Up
-- Suppressions are kept 3 years from the last bounce or complaint, then deleted by the retention job (since
-- 2026-12-08; was: permanent). last_at moves on every new bounce, complaint or manual suppression of the same address
-- and sender domain. Existing rows start NULL: the retention job dates them from the address's latest bounce /
-- complaint event (created_at when there is none) before it deletes anything. The address HMAC needs the pepper, so
-- that cannot happen here. A NULL row is never deleted, so nothing goes early.
ALTER TABLE suppressions ADD COLUMN last_at timestamptz DEFAULT now();
UPDATE suppressions SET last_at = NULL;
CREATE INDEX suppressions_permanent_last_at ON suppressions (last_at) WHERE expires_at IS NULL;
CREATE INDEX suppressions_undated ON suppressions (sender_domain) WHERE last_at IS NULL;

-- +goose Down
DROP INDEX suppressions_undated;
DROP INDEX suppressions_permanent_last_at;
ALTER TABLE suppressions DROP COLUMN last_at;
