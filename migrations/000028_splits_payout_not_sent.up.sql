-- A payout whose transfer never reached the provider, after every retry.

ALTER TABLE splits.run_items
    DROP CONSTRAINT run_items_failure_reason_check,
    ADD CONSTRAINT run_items_failure_reason_check
        CHECK (failure_reason IN ('kyc_required', 'transaction_limit', 'daily_limit', 'rejected', 'provider_failed', 'reversed',
                                  'not_sent'));
