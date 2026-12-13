-- What a transaction's detail and receipt show: the split it came from,
-- the provider's reference, why it failed, and the ledger journal and
-- account that settled it.

ALTER TABLE reporting.transactions
    ADD COLUMN split_run_id       uuid,
    ADD COLUMN rule_name          text CHECK (length(rule_name) BETWEEN 1 AND 200),
    ADD COLUMN provider_reference text CHECK (length(provider_reference) BETWEEN 1 AND 200),
    ADD COLUMN failure_reason     text CHECK (length(failure_reason) BETWEEN 1 AND 300),
    ADD COLUMN journal_id         uuid,
    ADD COLUMN ledger_account_id  uuid,
    ADD CONSTRAINT transactions_journal CHECK ((journal_id IS NULL) = (ledger_account_id IS NULL));
