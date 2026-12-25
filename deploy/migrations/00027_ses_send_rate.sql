-- +goose Up
-- The SES account's sending rate (GetAccount MaxSendRate, recipients per second), read by the leader together with the
-- 24-hour quota and stored next to it, so every replica applies the same value. 0 = never read. The two values are
-- read independently: account_read_at is the quota's last read, account_rate_read_at the rate's. account_failed_at is
-- the last read that failed, for either value; it counts for a value when it is later than that value's own time.
ALTER TABLE send_control ADD COLUMN account_max_rate double precision NOT NULL DEFAULT 0,
    ADD COLUMN account_rate_read_at timestamptz,
    ADD COLUMN account_failed_at timestamptz;

-- The places booked in the account's rate, by the queue and the relay on every replica: whoever asks first goes first,
-- and together they stay within the rate in every single second, also when the leader changes. One row; every booking
-- is one statement, so no replica can hold the row's lock while it is away.
CREATE TABLE send_pace (
    id        smallint PRIMARY KEY CHECK (id = 1),
    booked_at timestamptz[] NOT NULL DEFAULT '{}',     -- when each message starts, in order: the last second's and those ahead
    booked_n  integer[] NOT NULL DEFAULT '{}'          -- its recipients
);
INSERT INTO send_pace (id) VALUES (1);

-- The relay's bounce reports of the last 24 hours: mail that has no row in messages but counts for the daily limit.
CREATE TABLE relay_reports (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    sent_at    timestamptz NOT NULL DEFAULT now(),
    recipients integer NOT NULL
);
CREATE INDEX relay_reports_sent_at ON relay_reports (sent_at);

-- +goose Down
DROP TABLE relay_reports;
DROP TABLE send_pace;
ALTER TABLE send_control DROP COLUMN account_max_rate, DROP COLUMN account_rate_read_at, DROP COLUMN account_failed_at;
