-- Idempotency keys for requests that change money. A row is claimed before
-- the handler runs and holds the response once it finishes.

CREATE SCHEMA idempotency;

CREATE TABLE idempotency.keys (
    id               uuid PRIMARY KEY,
    user_id          uuid NOT NULL,
    key              text NOT NULL CHECK (key ~ '^[!-~]{1,255}$'),
    -- sha256 of the method, path and body.
    request_hash     bytea NOT NULL CHECK (length(request_hash) = 32),
    status           text NOT NULL CHECK (status IN ('in_flight', 'done')),
    response_status  integer CHECK (response_status BETWEEN 100 AND 599),
    content_type     text NOT NULL DEFAULT '' CHECK (length(content_type) <= 255),
    response_body    bytea,
    created_at       timestamptz NOT NULL,
    -- An in-flight claim older than this was abandoned and may be taken over.
    locked_until     timestamptz NOT NULL,
    expires_at       timestamptz NOT NULL,

    CONSTRAINT keys_user_key UNIQUE (user_id, key),
    CONSTRAINT keys_done_has_response CHECK ((status = 'done') = (response_status IS NOT NULL AND response_body IS NOT NULL)),
    CONSTRAINT keys_time_order CHECK (created_at <= locked_until AND locked_until <= expires_at)
);

CREATE INDEX keys_expires_at_idx ON idempotency.keys (expires_at);
