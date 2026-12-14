-- Closed accounts can't be represented before this migration; they go back
-- to active (or failed, if they were never opened) with their closure
-- details dropped.
DROP INDEX salary.accounts_to_deactivate;
ALTER TABLE salary.accounts DROP CONSTRAINT accounts_closed_check;
UPDATE salary.accounts
   SET status = CASE WHEN customer_code IS NOT NULL AND account_number IS NOT NULL AND ledger_account_id IS NOT NULL
                     THEN 'active' ELSE 'failed' END
 WHERE status = 'closed';
ALTER TABLE salary.accounts
    DROP COLUMN closed_at,
    DROP COLUMN deactivated_at,
    DROP COLUMN deactivation_error,
    DROP COLUMN deactivation_attempts,
    DROP COLUMN next_deactivation_at;
ALTER TABLE salary.accounts DROP CONSTRAINT accounts_status_check;
ALTER TABLE salary.accounts ADD CONSTRAINT accounts_status_check
    CHECK (status IN ('pending', 'active', 'failed'));
