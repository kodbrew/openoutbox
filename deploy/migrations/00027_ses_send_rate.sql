-- +goose Up
-- The SES account's sending rate (GetAccount MaxSendRate, recipients per second), read by the leader together with the
-- 24-hour quota and stored next to it, so every replica applies the same value. 0 = never read. The two values are
-- read independently: account_read_at is the quota's last read, account_rate_read_at the rate's. account_failed_at is
-- the last read that failed, for either value; it counts for a value when it is later than that value's own time.
ALTER TABLE send_control ADD COLUMN account_max_rate double precision NOT NULL DEFAULT 0,
    ADD COLUMN account_rate_read_at timestamptz,
    ADD COLUMN account_failed_at timestamptz;

-- What was just handed to SES, by the queue and the relay on every replica, so that together they stay within the
-- account's rate in every single second, also when the leader changes. One row; every send updates it in a short
-- SELECT ... FOR UPDATE transaction (no session state: safe under PgBouncer transaction pooling).
CREATE TABLE send_pace (
    id        smallint PRIMARY KEY CHECK (id = 1),
    last_at   timestamptz,                             -- the last send
    owed      double precision NOT NULL DEFAULT 0,     -- recipients still to be paid for at last_at, at the current rate
    recent_at timestamptz[] NOT NULL DEFAULT '{}',     -- the sends of the last second, and their recipients
    recent_n  integer[] NOT NULL DEFAULT '{}'
);
INSERT INTO send_pace (id) VALUES (1);

-- +goose Down
DROP TABLE send_pace;
ALTER TABLE send_control DROP COLUMN account_max_rate, DROP COLUMN account_rate_read_at, DROP COLUMN account_failed_at;
