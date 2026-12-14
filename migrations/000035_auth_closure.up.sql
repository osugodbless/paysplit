-- A closed account can't sign in. Its rows are kept: financial records
-- outlive the account.
ALTER TABLE auth.users ADD COLUMN closed_at timestamptz;
