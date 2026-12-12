-- Beneficiaries: bank accounts a user sends money to, each registered as a
-- payment provider transfer recipient.

CREATE SCHEMA beneficiary;

CREATE TABLE beneficiary.beneficiaries (
    id             uuid PRIMARY KEY,
    user_id        uuid NOT NULL,
    name           text NOT NULL CHECK (length(name) BETWEEN 1 AND 60),
    category       text NOT NULL CHECK (category IN ('family', 'personal', 'rent', 'utilities', 'education', 'bills', 'other')),
    bank_code      text NOT NULL CHECK (bank_code ~ '^[0-9A-Za-z]{1,20}$'),
    bank_name      text NOT NULL,
    -- A 10-digit NUBAN. Never returned unmasked.
    account_number text NOT NULL CHECK (account_number ~ '^[0-9]{10}$'),
    -- The name the bank holds for the account.
    account_name   text NOT NULL CHECK (length(account_name) BETWEEN 1 AND 200),
    recipient_code text NOT NULL CHECK (length(recipient_code) BETWEEN 1 AND 100),
    narration      text NOT NULL DEFAULT '' CHECK (length(narration) <= 100),
    created_at     timestamptz NOT NULL,
    updated_at     timestamptz NOT NULL,
    -- Deleted beneficiaries keep their row so transfer history still resolves.
    deleted_at     timestamptz
);

CREATE UNIQUE INDEX beneficiaries_user_account_key ON beneficiary.beneficiaries (user_id, bank_code, account_number) WHERE deleted_at IS NULL;
CREATE INDEX beneficiaries_user_idx ON beneficiary.beneficiaries (user_id, created_at) WHERE deleted_at IS NULL;
