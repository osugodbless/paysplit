-- Drops the split and transfer notices, which the older types can't hold.
DELETE FROM notify.email_outbox
    WHERE notification_id IN (SELECT id FROM notify.notifications
                               WHERE type IN ('split_executed', 'split_insufficient_funds', 'transfer_retrying'));
DELETE FROM notify.notifications WHERE type IN ('split_executed', 'split_insufficient_funds', 'transfer_retrying');

ALTER TABLE notify.notifications DROP CONSTRAINT notifications_type_check;
ALTER TABLE notify.notifications ADD CONSTRAINT notifications_type_check
    CHECK (type IN ('welcome', 'verification_result', 'salary_received', 'disbursement_receipt',
                    'transfer_failed', 'monthly_summary', 'security_alert', 'email_verification',
                    'password_reset'));
