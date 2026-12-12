-- Identity submissions: a keyed hash of each verified BVN or NIN, so one
-- identity can't be verified on two accounts, and every attempt, for the
-- retry limit. An attempt is pending while the provider is asked. Neither
-- table holds a full identifier.

ALTER TABLE kyc.profiles ADD COLUMN identity_hash bytea CHECK (octet_length(identity_hash) = 64);

-- Set only once the provider confirms the identity.
CREATE UNIQUE INDEX profiles_identity_hash_key ON kyc.profiles (identity_hash);

CREATE TABLE kyc.identity_attempts (
    id               uuid PRIMARY KEY,
    user_id          uuid NOT NULL,
    method           text NOT NULL CHECK (method IN ('bvn', 'nin')),
    identifier_last4 text NOT NULL CHECK (identifier_last4 ~ '^[0-9]{4}$'),
    outcome          text NOT NULL CHECK (outcome IN ('pending', 'matched', 'mismatch', 'not_found', 'unavailable')),
    created_at       timestamptz NOT NULL
);

CREATE INDEX identity_attempts_user_created_idx ON kyc.identity_attempts (user_id, created_at);
