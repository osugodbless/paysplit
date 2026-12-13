-- Drops the split reminders, which the older types can't hold.
DELETE FROM notify.notification_preferences WHERE type = 'split_reminder';
DELETE FROM notify.email_outbox
    WHERE notification_id IN (SELECT id FROM notify.notifications WHERE type = 'split_reminder');
DELETE FROM notify.notifications WHERE type = 'split_reminder';

ALTER TABLE notify.notification_preferences DROP CONSTRAINT notification_preferences_type_check;
ALTER TABLE notify.notification_preferences ADD CONSTRAINT notification_preferences_type_check
    CHECK (type IN ('salary_received', 'disbursement_receipt', 'monthly_summary'));

ALTER TABLE notify.notifications DROP CONSTRAINT notifications_type_check;
ALTER TABLE notify.notifications ADD CONSTRAINT notifications_type_check
    CHECK (type IN ('welcome', 'verification_result', 'salary_received', 'disbursement_receipt',
                    'transfer_failed', 'monthly_summary', 'security_alert', 'email_verification',
                    'password_reset', 'split_executed', 'split_insufficient_funds', 'transfer_retrying'));
