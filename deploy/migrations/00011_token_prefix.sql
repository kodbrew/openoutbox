-- +goose Up
-- New tokens get the id prefix oobk_; ids of earlier releases (kbmk_) stay valid forever.
ALTER TABLE tokens DROP CONSTRAINT tokens_check;
ALTER TABLE tokens ADD CONSTRAINT tokens_id_format
    CHECK (id LIKE 'oobk\_' || mode || '\_%' OR id LIKE 'kbmk\_' || mode || '\_%');

-- +goose Down
-- Fails while an oobk_ token exists: revoke and delete those first.
ALTER TABLE tokens DROP CONSTRAINT tokens_id_format;
ALTER TABLE tokens ADD CONSTRAINT tokens_check CHECK (id LIKE 'kbmk\_' || mode || '\_%');
