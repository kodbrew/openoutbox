-- +goose Up
-- What the domain check last read from the SES identity. mail_from: its MAIL FROM domain (NULL: not read yet, '': none).
-- identity_origin: 'created' when OpenOutbox created the identity, 'existing' when it was there at the first check. A
-- manual domain's existing identity is only read, never changed; its records follow the identity's own settings.
ALTER TABLE domains ADD COLUMN mail_from text,
    ADD COLUMN identity_origin text CHECK (identity_origin IN ('created', 'existing'));
-- Before this, every check set the MAIL FROM to send.<domain>, so a domain with DKIM tokens has an identity set up as
-- OpenOutbox sets it up.
UPDATE domains SET identity_origin = 'created', mail_from = 'send.' || domain WHERE cardinality(dkim_tokens) > 0;

-- +goose Down
ALTER TABLE domains DROP COLUMN mail_from, DROP COLUMN identity_origin;
