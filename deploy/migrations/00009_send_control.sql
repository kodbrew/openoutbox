-- +goose Up
-- The sending state shared by every replica: the leader's queue sender and the SMTP relay (any replica) obey one pause /
-- warmup state, so an SES throttle or an operator's pause seen by one path stops the other too. One row; every change
-- is a short SELECT ... FOR UPDATE transaction (no session state: safe under PgBouncer transaction pooling).
CREATE TABLE send_control (
    id             smallint PRIMARY KEY CHECK (id = 1),
    state          text NOT NULL DEFAULT 'normal'
                   CHECK (state IN ('normal', 'paused', 'warmup', 'paused_quota', 'manual')),
    resume_at      timestamptz,              -- paused, paused_quota: when the timed pause ends
    warm_start     timestamptz,              -- warmup: when it began (the rate doubles every step from here)
    cooldown_ms    bigint NOT NULL DEFAULT 0, -- the next throttle's pause doubles from this
    changed_at     timestamptz NOT NULL DEFAULT now(),
    manual_by      text NOT NULL DEFAULT '',  -- the last manual pause / resume: who and why (admin pause|resume)
    manual_reason  text NOT NULL DEFAULT '',
    -- The SES account's 24-hour sending quota (GetAccount Max24HourSend), read by the leader; the shares are computed
    -- from it with a safety margin. 0 = never read (the OPENOUTBOX_ACCOUNT_DAILY fallback applies).
    account_max24h double precision NOT NULL DEFAULT 0,
    account_read_at timestamptz
);
INSERT INTO send_control (id) VALUES (1);

-- +goose Down
DROP TABLE send_control;
