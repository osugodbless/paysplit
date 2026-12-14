-- A closed salary account keeps its number and ledger account for the
-- records. It is deactivated at the provider after the closure commits;
-- deactivated_at is set once the provider confirms.

ALTER TABLE salary.accounts DROP CONSTRAINT accounts_status_check;
ALTER TABLE salary.accounts ADD CONSTRAINT accounts_status_check
    CHECK (status IN ('pending', 'active', 'failed', 'closed'));

ALTER TABLE salary.accounts
    ADD COLUMN closed_at              timestamptz,
    ADD COLUMN deactivated_at         timestamptz,
    -- Why the provider refused to deactivate it, for a person to look at.
    ADD COLUMN deactivation_error     text NOT NULL DEFAULT '' CHECK (length(deactivation_error) <= 300),
    ADD COLUMN deactivation_attempts  integer NOT NULL DEFAULT 0 CHECK (deactivation_attempts >= 0),
    ADD COLUMN next_deactivation_at   timestamptz,
    ADD CONSTRAINT accounts_closed_check CHECK ((status = 'closed') = (closed_at IS NOT NULL));

-- The worker's queue: closed accounts the provider hasn't deactivated yet.
CREATE INDEX accounts_to_deactivate ON salary.accounts (next_deactivation_at)
    WHERE status = 'closed' AND deactivated_at IS NULL AND provider_account_id IS NOT NULL AND deactivation_error = '';
