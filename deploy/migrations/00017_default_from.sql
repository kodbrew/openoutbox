-- +goose Up
-- An application's default sender: a request without a From address uses default_from, and one without a display
-- name uses default_from_name. Both empty (no default) for every application, so nothing changes until set. The
-- address must still pass the application's sender rules when a message uses it.
ALTER TABLE apps ADD COLUMN default_from text NOT NULL DEFAULT '',
    ADD COLUMN default_from_name text NOT NULL DEFAULT '' CHECK (char_length(default_from_name) <= 100);

-- +goose Down
ALTER TABLE apps DROP COLUMN default_from, DROP COLUMN default_from_name;
