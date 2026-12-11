-- Notifications and their email outbox (PRODUCT.md FR-24). user_id is not a
-- foreign key: users belong to the auth module.

CREATE SCHEMA notify;

CREATE TABLE notify.notifications (
    id         uuid PRIMARY KEY,
    user_id    uuid NOT NULL,
    type       text NOT NULL CHECK (type IN ('welcome', 'verification_result', 'salary_received',
                   'disbursement_receipt', 'transfer_failed', 'monthly_summary', 'security_alert')),
    event_key  text NOT NULL CHECK (length(event_key) BETWEEN 1 AND 200),
    title      text NOT NULL,
    body       text NOT NULL,
    created_at timestamptz NOT NULL,
    read_at    timestamptz,

    -- One notice per event (FR-24: duplicate notifications are avoided).
    CONSTRAINT notifications_once_per_event UNIQUE (user_id, type, event_key)
);

CREATE INDEX notifications_user_idx ON notify.notifications (user_id, created_at DESC);
CREATE INDEX notifications_unread_idx ON notify.notifications (user_id) WHERE read_at IS NULL;

-- Only optional types can be switched off; no row means enabled.
CREATE TABLE notify.notification_preferences (
    user_id       uuid NOT NULL,
    type          text NOT NULL CHECK (type IN ('salary_received', 'disbursement_receipt', 'monthly_summary')),
    email_enabled boolean NOT NULL,
    updated_at    timestamptz NOT NULL,
    PRIMARY KEY (user_id, type)
);

CREATE TABLE notify.email_outbox (
    id              uuid PRIMARY KEY,
    notification_id uuid NOT NULL UNIQUE REFERENCES notify.notifications (id),
    status          text NOT NULL CHECK (status IN ('pending', 'sent', 'failed')),
    attempts        integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    -- A claimed row is pushed ahead by a lease, so a crashed send is retried.
    next_attempt_at timestamptz NOT NULL,
    last_error      text,
    created_at      timestamptz NOT NULL,
    sent_at         timestamptz,

    CONSTRAINT email_outbox_sent_at CHECK ((status = 'sent') = (sent_at IS NOT NULL))
);

CREATE INDEX email_outbox_due_idx ON notify.email_outbox (next_attempt_at) WHERE status = 'pending';
