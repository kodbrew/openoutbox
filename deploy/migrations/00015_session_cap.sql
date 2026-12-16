-- +goose Up
-- How a session signed in, and when it ends at the latest however active it is: 30 days after a password sign-in,
-- 12 hours after a single sign-on one (then the identity provider is asked again).
ALTER TABLE sessions ADD COLUMN method text NOT NULL DEFAULT 'password'
        CHECK (method IN ('password', 'setup_link', 'oidc')),
    ADD COLUMN max_expires_at timestamptz;
UPDATE sessions SET max_expires_at = created_at + interval '30 days';
ALTER TABLE sessions ALTER COLUMN max_expires_at SET NOT NULL;

-- +goose Down
ALTER TABLE sessions DROP COLUMN method, DROP COLUMN max_expires_at;
