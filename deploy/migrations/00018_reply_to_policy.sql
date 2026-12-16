-- +goose Up
-- Which Reply-To addresses an application may set:
--   any:            any address (what every application could do before; existing applications keep it);
--   sender_domains: only addresses on the domains of its sender rules (the default for new applications);
--   domains:        only addresses on reply_to_domains;
--   none:           no Reply-To at all.
-- A request that breaks it is refused with reply_to_not_allowed.
ALTER TABLE apps ADD COLUMN reply_to_mode text NOT NULL DEFAULT 'any'
        CHECK (reply_to_mode IN ('any', 'sender_domains', 'domains', 'none')),
    ADD COLUMN reply_to_domains text[] NOT NULL DEFAULT '{}';
ALTER TABLE apps ALTER COLUMN reply_to_mode SET DEFAULT 'sender_domains';

-- +goose Down
ALTER TABLE apps DROP COLUMN reply_to_mode, DROP COLUMN reply_to_domains;
