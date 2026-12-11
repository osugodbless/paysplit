CREATE SCHEMA auth;

CREATE TABLE auth.users (
    id                uuid PRIMARY KEY,
    first_name        text NOT NULL CHECK (length(first_name) BETWEEN 1 AND 100),
    last_name         text NOT NULL CHECK (length(last_name) BETWEEN 1 AND 100),
    -- Stored lowercased, so the unique constraint is case-insensitive.
    email             text NOT NULL CHECK (length(email) BETWEEN 3 AND 254 AND email = lower(email)),
    password_hash     text NOT NULL,
    email_verified_at timestamptz,
    created_at        timestamptz NOT NULL,
    updated_at        timestamptz NOT NULL,

    CONSTRAINT users_email_key UNIQUE (email)
);
