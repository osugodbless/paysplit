-- One-time codes sent by email. Only a hash of each code is stored.
CREATE TABLE auth.tokens (
    id          uuid PRIMARY KEY,
    user_id     uuid NOT NULL REFERENCES auth.users (id) ON DELETE CASCADE,
    purpose     text NOT NULL CHECK (purpose IN ('email_verification')),
    code_hash   bytea NOT NULL CHECK (length(code_hash) = 32),
    attempts    integer NOT NULL CHECK (attempts BETWEEN 0 AND 5),
    expires_at  timestamptz NOT NULL,
    created_at  timestamptz NOT NULL,
    -- Set when the code is used, burned by wrong guesses or replaced.
    consumed_at timestamptz,

    CONSTRAINT tokens_expire_after_creation CHECK (expires_at > created_at)
);

-- At most one live code per user and purpose.
CREATE UNIQUE INDEX tokens_one_live_idx ON auth.tokens (user_id, purpose) WHERE consumed_at IS NULL;
-- Resend limits count a user's recent codes.
CREATE INDEX tokens_recent_idx ON auth.tokens (user_id, purpose, created_at);
