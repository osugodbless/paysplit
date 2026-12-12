-- Salary incomes: each confirmed payment into a user's salary account.

CREATE TABLE salary.incomes (
    id                      uuid PRIMARY KEY,
    user_id                 uuid NOT NULL REFERENCES salary.accounts (user_id),
    -- The provider's payment reference: one income per payment.
    provider_reference      text NOT NULL CHECK (length(provider_reference) BETWEEN 1 AND 100),
    provider_transaction_id bigint NOT NULL,
    amount                  bigint NOT NULL CHECK (amount > 0),
    currency                text NOT NULL CHECK (currency = 'NGN'),
    channel                 text NOT NULL DEFAULT '',
    paid_at                 timestamptz NOT NULL,
    -- The journal that credited the salary ledger account.
    journal_id              uuid NOT NULL,
    -- unsplit until a split run takes it.
    split_status            text NOT NULL DEFAULT 'unsplit' CHECK (split_status IN ('unsplit', 'split')),
    created_at              timestamptz NOT NULL,
    CONSTRAINT incomes_provider_reference_key UNIQUE (provider_reference),
    CONSTRAINT incomes_journal_key UNIQUE (journal_id)
);

CREATE INDEX incomes_user_paid_idx ON salary.incomes (user_id, paid_at DESC);
CREATE INDEX incomes_unsplit_idx ON salary.incomes (user_id) WHERE split_status = 'unsplit';
