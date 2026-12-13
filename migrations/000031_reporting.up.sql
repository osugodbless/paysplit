-- The transaction history: one row per money movement a user sees, written
-- by the module that owns the movement. user_id and source_id are not
-- foreign keys: they belong to other modules.

CREATE SCHEMA reporting;

CREATE TABLE reporting.transactions (
    id               uuid PRIMARY KEY,
    user_id          uuid NOT NULL,
    -- What the row reports, e.g. a salary income or a split item.
    source           text NOT NULL CHECK (source IN ('salary_income', 'split_item')),
    source_id        uuid NOT NULL,
    type             text NOT NULL CHECK (type IN ('salary_received', 'wallet_allocation', 'beneficiary_transfer')),
    status           text NOT NULL CHECK (status IN ('pending', 'retrying', 'successful', 'failed', 'reversed')),
    amount           bigint NOT NULL CHECK (amount > 0),
    reference        text NOT NULL CHECK (length(reference) BETWEEN 1 AND 200),
    description      text NOT NULL CHECK (length(description) BETWEEN 1 AND 300),
    category         text CHECK (length(category) BETWEEN 1 AND 100),
    source_name      text NOT NULL CHECK (length(source_name) BETWEEN 1 AND 200),
    destination_type text NOT NULL CHECK (destination_type IN ('salary_account', 'wallet', 'beneficiary')),
    destination_id   uuid,
    destination_name text NOT NULL CHECK (length(destination_name) BETWEEN 1 AND 200),
    occurred_at      timestamptz NOT NULL,
    updated_at       timestamptz NOT NULL,

    -- A repeated event updates its row; it never adds one.
    CONSTRAINT transactions_once_per_source UNIQUE (source, source_id),
    CONSTRAINT transactions_destination CHECK ((destination_type = 'salary_account') = (destination_id IS NULL))
);

CREATE INDEX transactions_user_idx ON reporting.transactions (user_id, occurred_at DESC, id DESC);
CREATE INDEX transactions_destination_idx ON reporting.transactions (user_id, destination_id, occurred_at DESC, id DESC)
    WHERE destination_id IS NOT NULL;
