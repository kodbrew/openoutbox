-- +goose Up
-- Mixed DNS modes. auto: the domain's zone is in the Cloudflare token's account and the leader writes its records.
-- manual: the leader still creates the SES identity, but the operator publishes the records; the leader looks them up
-- and marks the domain ready once they and the SES identity check out. NULL: not decided yet (the first check decides
-- from the Cloudflare zone lookup; no token means manual).
ALTER TABLE domains ADD COLUMN dns_mode text CHECK (dns_mode IN ('auto', 'manual'));
-- 'external' meant "not in the token's Cloudflare account; never sends". Those domains become manual and start over.
UPDATE domains SET dns_mode = 'manual', status = 'pending', detail = '', next_check_at = now() WHERE status = 'external';
-- Only the Cloudflare path stores DKIM tokens: a domain with tokens was set up by it. A domain checked before with no
-- tokens and a final status was set by hand (admin domain-set): manual. A domain never checked, or still being set up
-- without tokens, is decided at its next check.
UPDATE domains SET dns_mode = 'auto' WHERE dns_mode IS NULL AND cardinality(dkim_tokens) > 0;
UPDATE domains SET dns_mode = 'manual' WHERE dns_mode IS NULL AND checked_at IS NOT NULL AND status NOT IN ('pending', 'verifying');

-- +goose Down
UPDATE domains SET status = 'external', detail = 'not_in_cloudflare' WHERE dns_mode = 'manual' AND status <> 'ready';
ALTER TABLE domains DROP COLUMN dns_mode;
