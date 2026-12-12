-- Test salary pay-ins admins start through the payment provider. A pay-in
-- is confirmed only by the income the salary module records for its
-- reference, so no confirmed status is stored here.

CREATE SCHEMA payins;

CREATE TABLE payins.payins (
    id              uuid PRIMARY KEY,
    user_id         uuid NOT NULL,
    admin_id        uuid NOT NULL,
    -- Kobo, ₦100.00 to ₦10,000,000.00.
    amount          bigint NOT NULL CHECK (amount BETWEEN 10000 AND 1000000000),
    reference       text NOT NULL UNIQUE CHECK (reference ~ '^payin-[0-9a-f-]{36}$'),
    -- initiating until the provider answers; processing until the income
    -- arrives; failed when the provider refused or declined the charge.
    status          text NOT NULL CHECK (status IN ('initiating', 'processing', 'failed')),
    provider_status text NOT NULL DEFAULT '' CHECK (length(provider_status) <= 50),
    failure_reason  text NOT NULL DEFAULT '' CHECK (length(failure_reason) <= 300),
    created_at      timestamptz NOT NULL,
    updated_at      timestamptz NOT NULL
);

CREATE INDEX payins_created_idx ON payins.payins (created_at DESC, id DESC);
CREATE INDEX payins_user_idx ON payins.payins (user_id, created_at DESC);
