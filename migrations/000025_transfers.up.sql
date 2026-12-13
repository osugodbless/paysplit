-- Beneficiary transfers: one row per attempt to send a split item's money.

CREATE SCHEMA transfers;

CREATE TABLE transfers.transfers (
    id             uuid PRIMARY KEY,
    user_id        uuid NOT NULL,
    run_id         uuid NOT NULL,
    item_id        uuid NOT NULL,
    beneficiary_id uuid NOT NULL,
    -- The provider's recipient when the split ran, e.g. RCP_m7ljkv8leesep7p.
    recipient_code text NOT NULL CHECK (recipient_code <> ''),
    -- Kobo.
    amount         bigint NOT NULL CHECK (amount > 0),
    reason         text NOT NULL,
    attempt        smallint NOT NULL CHECK (attempt >= 1),
    -- Sent to the provider; unique per attempt.
    reference      text NOT NULL UNIQUE,
    -- queued: waiting to send. sending: the request may be on its way.
    -- submitted: the provider accepted it. unknown: no clear answer, verify
    -- before anything else. failed: nothing was sent.
    status         text NOT NULL CHECK (status IN ('queued', 'sending', 'submitted', 'unknown', 'successful', 'failed', 'reversed')),
    transfer_code  text,
    failure_reason text CHECK (failure_reason IN ('kyc_required', 'transaction_limit', 'daily_limit', 'rejected')),
    last_error     text,
    -- When it was handed to the provider; counts toward that day's limit.
    sent_at        timestamptz,
    -- A queued transfer waits until then, after a check that errored.
    next_attempt_at timestamptz NOT NULL,
    created_at     timestamptz NOT NULL,
    updated_at     timestamptz NOT NULL,
    CONSTRAINT transfers_attempt_key UNIQUE (item_id, attempt),
    CHECK ((status = 'failed') = (failure_reason IS NOT NULL)),
    CHECK (status IN ('queued', 'failed') OR sent_at IS NOT NULL),
    CHECK (status NOT IN ('submitted', 'successful', 'reversed') OR transfer_code IS NOT NULL)
);

-- At most one live transfer per split item.
CREATE UNIQUE INDEX transfers_live_item_key ON transfers.transfers (item_id)
    WHERE status IN ('queued', 'sending', 'submitted', 'unknown', 'successful');

CREATE INDEX transfers_queued_idx ON transfers.transfers (next_attempt_at, id) WHERE status = 'queued';

CREATE INDEX transfers_user_sent_idx ON transfers.transfers (user_id, sent_at) WHERE sent_at IS NOT NULL;
