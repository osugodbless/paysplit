ALTER TABLE transfers.transfers
    DROP CONSTRAINT transfers_failure_reason_check,
    ADD CONSTRAINT transfers_failure_reason_check
        CHECK (failure_reason IN ('kyc_required', 'transaction_limit', 'daily_limit', 'rejected'));
