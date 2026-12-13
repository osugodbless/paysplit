DROP TABLE transfers.mismatches;

ALTER TABLE transfers.transfers
    DROP CONSTRAINT transfers_check_due,
    DROP CONSTRAINT transfers_failure_reason_check,
    ADD CONSTRAINT transfers_failure_reason_check
        CHECK (failure_reason IN ('kyc_required', 'transaction_limit', 'daily_limit', 'rejected', 'provider_failed', 'reversed')),
    DROP COLUMN check_attempts,
    DROP COLUMN next_check_at;
