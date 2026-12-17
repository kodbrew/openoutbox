-- +goose Up
-- The token pepper's fingerprint, HMAC-SHA256(pepper, 'openoutbox-pepper-check'), never the pepper itself. One row
-- at most. Every start compares its pepper with it and refuses a different one; the first start writes it.
CREATE TABLE pepper_check (
    id          boolean PRIMARY KEY DEFAULT true CHECK (id),
    fingerprint bytea NOT NULL CHECK (length(fingerprint) = 32),
    created_at  timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE pepper_check;
