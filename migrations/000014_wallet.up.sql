-- Wallets: named pots of money, each backed by its own ledger account.

CREATE SCHEMA wallet;

CREATE TABLE wallet.wallets (
    id                uuid PRIMARY KEY,
    user_id           uuid NOT NULL,
    name              text NOT NULL CHECK (length(name) BETWEEN 1 AND 60),
    category          text NOT NULL CHECK (category IN ('savings', 'emergency', 'rent', 'bills', 'education', 'travel', 'investment', 'other')),
    -- Kobo; NULL when the wallet has no target.
    target_amount     bigint CHECK (target_amount > 0),
    description       text NOT NULL DEFAULT '' CHECK (length(description) <= 280),
    ledger_account_id uuid NOT NULL UNIQUE,
    created_at        timestamptz NOT NULL,
    updated_at        timestamptz NOT NULL,
    -- Deleted wallets keep their row and ledger history.
    deleted_at        timestamptz
);

CREATE UNIQUE INDEX wallets_user_name_key ON wallet.wallets (user_id, lower(name)) WHERE deleted_at IS NULL;
CREATE INDEX wallets_user_idx ON wallet.wallets (user_id, created_at) WHERE deleted_at IS NULL;
