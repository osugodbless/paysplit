-- Roles, and login sessions with rotating refresh tokens.

ALTER TABLE auth.users ADD COLUMN role text NOT NULL DEFAULT 'user' CHECK (role IN ('user', 'admin'));

-- Each refresh replaces a row with a new one in the same family. Only hashes
-- of the tokens are stored.
CREATE TABLE auth.sessions (
    id                 uuid PRIMARY KEY,
    family_id          uuid NOT NULL,
    user_id            uuid NOT NULL REFERENCES auth.users (id) ON DELETE CASCADE,
    access_hash        bytea NOT NULL CHECK (length(access_hash) = 32),
    refresh_hash       bytea NOT NULL CHECK (length(refresh_hash) = 32),
    access_expires_at  timestamptz NOT NULL,
    -- The family's end: refreshing never moves it.
    refresh_expires_at timestamptz NOT NULL,
    created_at         timestamptz NOT NULL,
    -- Set when the refresh token is used; the row is then dead.
    rotated_at         timestamptz,
    revoked_at         timestamptz,

    CONSTRAINT sessions_access_hash_key UNIQUE (access_hash),
    CONSTRAINT sessions_refresh_hash_key UNIQUE (refresh_hash),
    CONSTRAINT sessions_expiry_order CHECK (created_at < access_expires_at AND access_expires_at <= refresh_expires_at)
);

CREATE INDEX sessions_family_idx ON auth.sessions (family_id);
CREATE INDEX sessions_user_live_idx ON auth.sessions (user_id) WHERE revoked_at IS NULL AND rotated_at IS NULL;
