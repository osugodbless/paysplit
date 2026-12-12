ALTER TABLE auth.sessions DROP COLUMN user_agent;
ALTER TABLE auth.users DROP COLUMN locked_until, DROP COLUMN failed_logins;
DELETE FROM auth.tokens WHERE purpose = 'password_reset';
ALTER TABLE auth.tokens DROP CONSTRAINT tokens_purpose_check;
ALTER TABLE auth.tokens ADD CONSTRAINT tokens_purpose_check CHECK (purpose IN ('email_verification'));
