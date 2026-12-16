-- +goose Up
-- What the reputation gate saw when it stopped an application: the 24-hour counts and rates and the thresholds that
-- applied (sent, bounced, complained, bounce_rate, complaint_rate, window_hours, min_sent, bounce_stop,
-- complaint_stop). Written with the stop, cleared when the stop lifts; the panel shows it as it was, not the rates
-- now. Applications stopped before this migration have none.
ALTER TABLE apps ADD COLUMN reputation_snapshot jsonb;

-- +goose Down
ALTER TABLE apps DROP COLUMN reputation_snapshot;
