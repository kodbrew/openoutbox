-- +goose Up
-- ACME (Let's Encrypt) state for the SMTP certificate. Private keys are sealed (secretbox, key derived from the pepper).
CREATE TABLE acme_account (
    id         smallint PRIMARY KEY CHECK (id = 1),
    key_sealed bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE acme_certs (
    domain     text PRIMARY KEY,
    cert_pem   bytea NOT NULL, -- leaf + chain
    key_sealed bytea NOT NULL,
    not_after  timestamptz NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE acme_certs;
DROP TABLE acme_account;
