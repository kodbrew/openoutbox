-- +goose Up
-- check_only: the leader only checks the domain. It never creates an SES identity for it, never changes its identity
-- and never writes a DNS record for it; readiness follows what SES reports. Every domain that is ready when this
-- migration runs gets it: earlier releases checked domains only with a Cloudflare token, so a ready domain was set up
-- by hand or by an earlier release, and it keeps working as it is.
-- dkim_origin, dkim_zone: the identity's SigningAttributesOrigin (AWS_SES, EXTERNAL for BYODKIM, AWS_SES_<REGION> for
-- Deterministic Easy DKIM) and SigningHostedZone as the last check read them; the DKIM CNAMEs point into that zone.
-- identity_origin 'parent': the domain has no identity of its own and sends under a verified parent domain's.
ALTER TABLE domains ADD COLUMN check_only boolean NOT NULL DEFAULT false,
    ADD COLUMN dkim_origin text NOT NULL DEFAULT '',
    ADD COLUMN dkim_zone text NOT NULL DEFAULT '';
UPDATE domains SET check_only = true WHERE status = 'ready';
ALTER TABLE domains DROP CONSTRAINT domains_identity_origin_check,
    ADD CONSTRAINT domains_identity_origin_check CHECK (identity_origin IN ('created', 'existing', 'parent'));

-- +goose Down
UPDATE domains SET identity_origin = NULL WHERE identity_origin = 'parent';
ALTER TABLE domains DROP CONSTRAINT domains_identity_origin_check,
    ADD CONSTRAINT domains_identity_origin_check CHECK (identity_origin IN ('created', 'existing'));
ALTER TABLE domains DROP COLUMN check_only, DROP COLUMN dkim_origin, DROP COLUMN dkim_zone;
