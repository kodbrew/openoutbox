-- +goose Up
-- Admin UI: its users (admin or viewer), their sessions, the audit log of every change made through the admin API, and
-- runtime settings that override the environment.
CREATE TABLE users (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    email           text NOT NULL UNIQUE CHECK (email = lower(email) AND length(email) BETWEEN 3 AND 254),
    name            text NOT NULL DEFAULT '' CHECK (length(name) <= 200),
    role            text NOT NULL DEFAULT 'viewer' CHECK (role IN ('admin', 'viewer')),
    password_hash   text,                  -- argon2id; NULL: no password (a pending invite, or single sign-on)
    oidc_issuer     text,
    oidc_subject    text,
    -- The one outstanding password link (setup or reset): SHA-256 of its token. Set by an admin or the CLI; any change
    -- to how the account signs in clears it.
    link_hash       bytea UNIQUE,
    link_purpose    text CHECK (link_purpose IN ('setup', 'reset')),
    link_expires_at timestamptz,
    disabled_at     timestamptz,
    last_login_at   timestamptz,
    -- Bumped by every change to how the account signs in or what it may do; a session is valid only in its epoch.
    auth_epoch      bigint NOT NULL DEFAULT 0,
    created_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (oidc_issuer, oidc_subject)
);

CREATE TABLE sessions (
    id_hash      bytea PRIMARY KEY, -- SHA-256 of the cookie value
    user_id      uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    csrf_token   text NOT NULL,
    auth_epoch   bigint NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    last_seen_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX sessions_user ON sessions (user_id);
CREATE INDEX sessions_expires ON sessions (expires_at);

-- Who changed what. actor is the user's email at the time ("cli" for the command line, "oidc" for a group sync);
-- before / after are the changed object's fields (never a secret, never message content).
CREATE TABLE audit_log (
    id      bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id uuid REFERENCES users (id) ON DELETE SET NULL,
    actor   text NOT NULL,
    action  text NOT NULL,
    target  text NOT NULL DEFAULT '',
    before  jsonb,
    after   jsonb,
    at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_log_action ON audit_log (action, id);

-- Runtime settings (retention.*). A row overrides the environment value; no row: the environment (or the default).
CREATE TABLE settings (
    key        text PRIMARY KEY,
    value      text NOT NULL,
    updated_by uuid REFERENCES users (id) ON DELETE SET NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE settings;
DROP TABLE audit_log;
DROP TABLE sessions;
DROP TABLE users;
