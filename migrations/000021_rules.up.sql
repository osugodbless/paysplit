-- Split rules: how each user's salary is shared out among their wallets
-- and beneficiaries.

CREATE SCHEMA rules;

CREATE TABLE rules.split_rules (
    id               uuid PRIMARY KEY,
    user_id          uuid NOT NULL,
    name             text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    destination_type text NOT NULL CHECK (destination_type IN ('wallet', 'beneficiary')),
    -- A wallet or beneficiary id, owned by user_id when the rule was made.
    destination_id   uuid NOT NULL,
    method           text NOT NULL CHECK (method IN ('fixed', 'percentage')),
    -- fixed: kobo. percentage: basis points of the original salary, 1 to 10000.
    amount           bigint CHECK (amount > 0),
    basis_points     integer CHECK (basis_points BETWEEN 1 AND 10000),
    priority         smallint NOT NULL CHECK (priority BETWEEN 1 AND 10),
    -- Only active rules execute; every rule starts as a draft.
    status           text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'active', 'paused')),
    created_at       timestamptz NOT NULL,
    updated_at       timestamptz NOT NULL,
    deleted_at       timestamptz,
    CHECK (method = 'fixed' AND amount IS NOT NULL AND basis_points IS NULL
        OR method = 'percentage' AND basis_points IS NOT NULL AND amount IS NULL)
);

-- One live rule per destination.
CREATE UNIQUE INDEX split_rules_destination_key ON rules.split_rules (destination_type, destination_id)
    WHERE deleted_at IS NULL;
-- Execution order: priority, then oldest first.
CREATE INDEX split_rules_user_order_idx ON rules.split_rules (user_id, priority, created_at)
    WHERE deleted_at IS NULL;
