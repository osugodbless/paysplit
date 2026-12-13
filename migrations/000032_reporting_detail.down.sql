ALTER TABLE reporting.transactions
    DROP CONSTRAINT transactions_journal,
    DROP COLUMN ledger_account_id,
    DROP COLUMN journal_id,
    DROP COLUMN failure_reason,
    DROP COLUMN provider_reference,
    DROP COLUMN rule_name,
    DROP COLUMN split_run_id;
