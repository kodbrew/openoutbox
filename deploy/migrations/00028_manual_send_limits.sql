-- +goose Up
-- Manual values of the two sending limits, set by an admin: recipients per second and per rolling 24 hours. NULL =
-- automatic (OPENOUTBOX_MAX_RATE for the rate, else the SES account's value). limits_revision counts the changes, so
-- that a change made on an outdated view is refused.
ALTER TABLE send_control ADD COLUMN manual_rate double precision CHECK (manual_rate > 0 AND manual_rate < 'Infinity'),
    ADD COLUMN manual_daily double precision CHECK (manual_daily > 0 AND manual_daily < 'Infinity'),
    ADD COLUMN limits_revision bigint NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE send_control DROP COLUMN manual_rate, DROP COLUMN manual_daily, DROP COLUMN limits_revision;
