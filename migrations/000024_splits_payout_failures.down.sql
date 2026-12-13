ALTER TABLE splits.run_items
    DROP CONSTRAINT run_items_failure_check,
    DROP COLUMN failure_reason;

ALTER TABLE splits.runs
    DROP CONSTRAINT runs_journal_check,
    ADD CONSTRAINT runs_check3 CHECK ((journal_id IS NULL) = (to_wallets + to_beneficiaries = 0));
