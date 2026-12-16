-- +goose Up
-- Records at the domain's MAIL FROM name that OpenOutbox does not own, as the last check found them: another MX (SES
-- needs exactly one, its own; the name must not receive mail) or another SPF record (two SPF records are a permanent
-- error). While there are any, OpenOutbox writes no MAIL FROM record there and SES sends with its own MAIL FROM.
ALTER TABLE domains ADD COLUMN mail_from_conflict text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE domains DROP COLUMN mail_from_conflict;
