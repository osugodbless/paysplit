-- Webhooks: every verified event is stored before it is processed.

CREATE SCHEMA webhooks;

CREATE TABLE webhooks.events (
    id              uuid PRIMARY KEY,
    provider        text NOT NULL CHECK (provider ~ '^[a-z][a-z0-9_]{0,29}$'),
    -- The same event delivered twice has the same key and is stored once.
    event_key       text NOT NULL CHECK (length(event_key) BETWEEN 1 AND 200),
    event_type      text NOT NULL CHECK (length(event_type) BETWEEN 1 AND 100),
    payload         jsonb NOT NULL,
    -- pending: waiting to be processed; processed: handled; ignored: no
    -- handler for the type; failed: gave up, waiting for a replay.
    status          text NOT NULL CHECK (status IN ('pending', 'processed', 'ignored', 'failed')),
    attempts        integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_attempt_at timestamptz NOT NULL,
    last_error      text CHECK (length(last_error) <= 500),
    received_at     timestamptz NOT NULL,
    processed_at    timestamptz,

    CONSTRAINT events_provider_key UNIQUE (provider, event_key)
);

CREATE INDEX events_due_idx ON webhooks.events (next_attempt_at) WHERE status = 'pending';
