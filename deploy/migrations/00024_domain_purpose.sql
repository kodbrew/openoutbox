-- +goose Up
-- What a domain sends, as an admin says it: transactional (receipts, resets, notifications), marketing (newsletters,
-- announcements), mixed (both), or '' (not said). It changes nothing in sending: the panel gives guidance from it, for
-- example to send marketing mail from a subdomain of its own.
ALTER TABLE domains ADD COLUMN purpose text NOT NULL DEFAULT ''
    CHECK (purpose IN ('', 'transactional', 'marketing', 'mixed'));

-- +goose Down
ALTER TABLE domains DROP COLUMN purpose;
