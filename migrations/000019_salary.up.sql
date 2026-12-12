-- Salary: each user's dedicated salary account at the payment provider.

CREATE SCHEMA salary;

CREATE TABLE salary.accounts (
    user_id             uuid PRIMARY KEY,
    status              text NOT NULL CHECK (status IN ('pending', 'active', 'failed')),
    -- Set once the provider has opened the account. Pay-ins are tied to
    -- the user by customer_code: test-bank account numbers can be shared.
    customer_code       text,
    provider_account_id bigint,
    account_number      text CHECK (account_number ~ '^[0-9]{10}$'),
    account_name        text,
    bank_name           text,
    -- The user's salary ledger account, opened with the provider account.
    ledger_account_id   uuid,
    -- Why the last attempt failed, safe to show the user.
    failure_reason      text NOT NULL DEFAULT '' CHECK (length(failure_reason) <= 300),
    attempts            integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    created_at          timestamptz NOT NULL,
    updated_at          timestamptz NOT NULL,
    CHECK (status <> 'active' OR (customer_code IS NOT NULL AND account_number IS NOT NULL
                                  AND ledger_account_id IS NOT NULL))
);

CREATE UNIQUE INDEX accounts_customer_code_key ON salary.accounts (customer_code);
CREATE UNIQUE INDEX accounts_ledger_account_key ON salary.accounts (ledger_account_id);
