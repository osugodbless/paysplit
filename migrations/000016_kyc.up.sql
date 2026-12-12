-- KYC: each user's verification status and the limits each tier allows.

CREATE SCHEMA kyc;

CREATE TABLE kyc.profiles (
    user_id              uuid PRIMARY KEY,
    status               text NOT NULL CHECK (status IN ('not_started', 'in_progress', 'pending_review', 'action_required',
                                                         'approved', 'rejected', 'reverification_required')),
    -- The identity document chosen, and only its last four digits.
    method               text CHECK (method IN ('bvn', 'nin')),
    identifier_last4     text CHECK (identifier_last4 ~ '^[0-9]{4}$'),
    identity_verified_at timestamptz,
    liveness_verified_at timestamptz,
    provider             text NOT NULL DEFAULT '',
    provider_reference   text NOT NULL DEFAULT '',
    -- Why action is required or the user was rejected, safe to show them.
    reason               text NOT NULL DEFAULT '' CHECK (length(reason) <= 300),
    approved_at          timestamptz,
    created_at           timestamptz NOT NULL,
    updated_at           timestamptz NOT NULL
);

CREATE TABLE kyc.tier_limits (
    tier            smallint PRIMARY KEY CHECK (tier >= 0),
    name            text NOT NULL,
    -- Kobo.
    per_transaction bigint NOT NULL CHECK (per_transaction >= 0),
    per_day         bigint NOT NULL CHECK (per_day >= per_transaction)
);

-- Proposed values: unverified users move no money; verified users move up
-- to ₦1,000,000 per transaction and ₦5,000,000 per day.
INSERT INTO kyc.tier_limits (tier, name, per_transaction, per_day) VALUES
    (0, 'unverified', 0, 0),
    (1, 'verified', 100000000, 500000000);
