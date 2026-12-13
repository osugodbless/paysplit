-- A beneficiary payout can also fail after the provider accepted it, or be
-- reversed after it was paid.

ALTER TABLE splits.run_items
    DROP CONSTRAINT run_items_failure_reason_check,
    ADD CONSTRAINT run_items_failure_reason_check
        CHECK (failure_reason IN ('kyc_required', 'transaction_limit', 'daily_limit', 'rejected', 'provider_failed', 'reversed'));
