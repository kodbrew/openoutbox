-- +goose Up
-- An idempotency key is remembered for 24 hours, as documented: within them a reuse returns the first message, after
-- them a reuse is a new message. Enqueue clears the key (NULL) of a message older than 24 hours when the key is used
-- again, so the unique (app_id, idempotency_key) constraint, which ignores NULLs, no longer holds it. Before, such a
-- reuse hit the constraint and failed with "unavailable" (issue #11).
ALTER TABLE messages ALTER COLUMN idempotency_key DROP NOT NULL;

-- +goose Down
UPDATE messages SET idempotency_key = 'expired-' || id WHERE idempotency_key IS NULL;
ALTER TABLE messages ALTER COLUMN idempotency_key SET NOT NULL;
