-- +goose Up
-- W3C trace context (traceparent, baggage) of the request that queued the message: the send job links to it.
ALTER TABLE messages ADD COLUMN trace_carrier jsonb NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE messages DROP COLUMN trace_carrier;
