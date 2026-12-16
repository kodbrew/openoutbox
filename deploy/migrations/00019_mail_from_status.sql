-- +goose Up
-- The SES state of a domain's custom MAIL FROM, as the last check read it: pending, success, failed (SES stopped
-- checking after 72 hours; the setup has to be started again), temporary_failure, or '' (none set, or not read yet).
-- It never holds a domain back: until it succeeds SES sends with its own MAIL FROM domain (USE_DEFAULT_VALUE).
ALTER TABLE domains ADD COLUMN mail_from_status text NOT NULL DEFAULT ''
    CHECK (mail_from_status IN ('', 'pending', 'success', 'failed', 'temporary_failure'));

-- +goose Down
ALTER TABLE domains DROP COLUMN mail_from_status;
