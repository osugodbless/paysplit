-- Password reset codes, login lockout and the device each session started on.

ALTER TABLE auth.tokens DROP CONSTRAINT tokens_purpose_check;
ALTER TABLE auth.tokens ADD CONSTRAINT tokens_purpose_check
    CHECK (purpose IN ('email_verification', 'password_reset'));

-- Consecutive failed logins since the last success, and the end of a lockout.
ALTER TABLE auth.users
    ADD COLUMN failed_logins integer NOT NULL DEFAULT 0 CHECK (failed_logins >= 0),
    ADD COLUMN locked_until  timestamptz;

-- The client's user agent at login, to spot a new device.
ALTER TABLE auth.sessions ADD COLUMN user_agent text NOT NULL DEFAULT '';
