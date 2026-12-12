-- Split runs: each salary income shared out by the user's active rules.

CREATE SCHEMA splits;

-- Each user's ledger account for money on its way to beneficiaries.
CREATE TABLE splits.payout_holds (
    user_id           uuid PRIMARY KEY,
    ledger_account_id uuid NOT NULL UNIQUE,
    created_at        timestamptz NOT NULL
);

CREATE TABLE splits.runs (
    id               uuid PRIMARY KEY,
    user_id          uuid NOT NULL,
    -- A salary income; it is split at most once.
    income_id        uuid NOT NULL,
    trigger          text NOT NULL CHECK (trigger IN ('automatic', 'manual')),
    -- Kobo. base is the income, which percentages are of; available is
    -- what the run could spend.
    base             bigint NOT NULL CHECK (base > 0),
    available        bigint NOT NULL CHECK (available BETWEEN 0 AND base),
    to_wallets       bigint NOT NULL CHECK (to_wallets >= 0),
    to_beneficiaries bigint NOT NULL CHECK (to_beneficiaries >= 0),
    -- What stays in the salary account.
    remainder        bigint NOT NULL CHECK (remainder >= 0),
    -- The journal that moved the money; null when nothing moved.
    journal_id       uuid UNIQUE,
    status           text NOT NULL CHECK (status IN ('pending', 'successful', 'partially_completed', 'failed')),
    created_at       timestamptz NOT NULL,
    updated_at       timestamptz NOT NULL,
    CONSTRAINT runs_income_key UNIQUE (income_id),
    CHECK (to_wallets + to_beneficiaries + remainder = base),
    CHECK (to_wallets + to_beneficiaries <= available),
    CHECK ((journal_id IS NULL) = (to_wallets + to_beneficiaries = 0))
);

CREATE INDEX runs_user_created_idx ON splits.runs (user_id, created_at DESC);

-- One item per rule the run executed, with the rule and destination as they
-- were, so history survives edits and deletes.
CREATE TABLE splits.run_items (
    id               uuid PRIMARY KEY,
    run_id           uuid NOT NULL REFERENCES splits.runs (id),
    position         smallint NOT NULL CHECK (position >= 1),
    rule_id          uuid NOT NULL,
    rule_name        text NOT NULL,
    destination_type text NOT NULL CHECK (destination_type IN ('wallet', 'beneficiary')),
    destination_id   uuid NOT NULL,
    destination_name text NOT NULL,
    method           text NOT NULL CHECK (method IN ('fixed', 'percentage')),
    amount           bigint CHECK (amount > 0),
    basis_points     integer CHECK (basis_points BETWEEN 1 AND 10000),
    priority         smallint NOT NULL CHECK (priority BETWEEN 1 AND 10),
    -- Kobo: what the rule asked for, what was left for it, what it got.
    requested        bigint NOT NULL CHECK (requested >= 0),
    available        bigint NOT NULL CHECK (available >= 0),
    actual           bigint NOT NULL CHECK (actual >= 0),
    -- Wallet items succeed at once; beneficiary items wait on a transfer.
    status           text NOT NULL CHECK (status IN ('successful', 'pending', 'failed', 'skipped')),
    skip_reason      text CHECK (skip_reason IN ('insufficient_funds', 'zero_amount')),
    created_at       timestamptz NOT NULL,
    updated_at       timestamptz NOT NULL,
    CONSTRAINT run_items_rule_key UNIQUE (run_id, rule_id),
    CONSTRAINT run_items_position_key UNIQUE (run_id, position),
    CHECK (method = 'fixed' AND amount IS NOT NULL AND basis_points IS NULL
        OR method = 'percentage' AND basis_points IS NOT NULL AND amount IS NULL),
    CHECK ((status = 'skipped') = (skip_reason IS NOT NULL)),
    CHECK (status IN ('successful', 'pending') AND actual = requested AND actual > 0
        OR status IN ('skipped', 'failed') AND actual = 0),
    CHECK (status <> 'pending' OR destination_type = 'beneficiary')
);
