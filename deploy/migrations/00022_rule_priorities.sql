-- +goose Up
-- The priorities a sender rule allows (1 critical, 2 transactional, 3 bulk). A message whose From address the rule
-- decides for (the most specific matching rule) must use one of them, or it is refused with
-- priority_not_allowed_for_sender. Every existing rule allows all three, so nothing changes until an admin limits one.
ALTER TABLE sender_rules ADD COLUMN priorities smallint[] NOT NULL DEFAULT '{1,2,3}'
    CHECK (cardinality(priorities) BETWEEN 1 AND 3 AND priorities <@ '{1,2,3}'::smallint[]);

-- +goose Down
ALTER TABLE sender_rules DROP COLUMN priorities;
