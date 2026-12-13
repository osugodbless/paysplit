-- Reconciling transfers whose outcome PaySplit doesn't know yet.

-- When a sending, submitted or unknown transfer is next checked with the
-- provider, and how many checks it has had.
ALTER TABLE transfers.transfers
    ADD COLUMN next_check_at  timestamptz,
    ADD COLUMN check_attempts integer NOT NULL DEFAULT 0 CHECK (check_attempts >= 0),
    DROP CONSTRAINT transfers_failure_reason_check,
    ADD CONSTRAINT transfers_failure_reason_check
        CHECK (failure_reason IN ('kyc_required', 'transaction_limit', 'daily_limit', 'rejected', 'provider_failed', 'reversed',
                                  'not_sent'));

UPDATE transfers.transfers SET next_check_at = updated_at WHERE status IN ('sending', 'submitted', 'unknown');

ALTER TABLE transfers.transfers
    ADD CONSTRAINT transfers_check_due CHECK ((status IN ('sending', 'submitted', 'unknown')) = (next_check_at IS NOT NULL));

CREATE INDEX transfers_check_idx ON transfers.transfers (next_check_at, id) WHERE next_check_at IS NOT NULL;

-- Where the provider disagrees with PaySplit's record of a transfer.
CREATE TABLE transfers.mismatches (
    id              uuid PRIMARY KEY,
    transfer_id     uuid NOT NULL REFERENCES transfers.transfers (id),
    kind            text NOT NULL CHECK (kind IN ('amount', 'status')),
    local_status    text NOT NULL,
    provider_status text NOT NULL,
    -- Kobo.
    local_amount    bigint NOT NULL,
    provider_amount bigint,
    detected_at     timestamptz NOT NULL,
    CONSTRAINT mismatches_once_key UNIQUE (transfer_id, kind, local_status, provider_status)
);
