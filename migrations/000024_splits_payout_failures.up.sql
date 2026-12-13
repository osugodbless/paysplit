-- A beneficiary payout that fails returns its money to the salary account:
-- the item records why, and the run's totals move with the money, so a run
-- can keep its journal while nothing is left allocated.

ALTER TABLE splits.runs
    DROP CONSTRAINT runs_check3,
    ADD CONSTRAINT runs_journal_check CHECK (journal_id IS NOT NULL OR to_wallets + to_beneficiaries = 0);

ALTER TABLE splits.run_items
    ADD COLUMN failure_reason text
        CHECK (failure_reason IN ('kyc_required', 'transaction_limit', 'daily_limit', 'rejected')),
    ADD CONSTRAINT run_items_failure_check CHECK ((status = 'failed') = (failure_reason IS NOT NULL));
