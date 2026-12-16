-- +goose Up
-- The custom MAIL FROM domain a sender domain should have: <label>.<domain> (default send.<domain>), or none when the
-- label is '' (custom MAIL FROM off: SES uses its own amazonses.com domain). It is a setting; mail_from (00014) stays
-- what the SES identity really has. A manual domain's existing identity is changed only when an admin changes this.
ALTER TABLE domains ADD COLUMN mail_from_label text NOT NULL DEFAULT 'send'
    CHECK (mail_from_label = '' OR mail_from_label ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$');
-- A manual domain whose existing identity has one label under the domain as its MAIL FROM, or none, keeps that as its
-- setting, so the setting says what SES has. Every other domain keeps send, which is what the checks set until now.
UPDATE domains SET mail_from_label = CASE WHEN mail_from = '' THEN '' ELSE left(mail_from, strpos(mail_from, '.') - 1) END
WHERE dns_mode = 'manual' AND identity_origin = 'existing' AND mail_from IS NOT NULL
    AND (mail_from = '' OR (mail_from LIKE '%.' || domain
        AND left(mail_from, length(mail_from) - length(domain) - 1) ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'));

-- +goose Down
ALTER TABLE domains DROP COLUMN mail_from_label;
