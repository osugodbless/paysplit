-- Adds the reminder sent the day before a split is expected. Like the other
-- optional notices, its email can be switched off.

ALTER TABLE notify.notifications DROP CONSTRAINT notifications_type_check;
ALTER TABLE notify.notifications ADD CONSTRAINT notifications_type_check
    CHECK (type IN ('welcome', 'verification_result', 'salary_received', 'disbursement_receipt',
                    'transfer_failed', 'monthly_summary', 'security_alert', 'email_verification',
                    'password_reset', 'split_executed', 'split_insufficient_funds', 'transfer_retrying',
                    'split_reminder'));

ALTER TABLE notify.notification_preferences DROP CONSTRAINT notification_preferences_type_check;
ALTER TABLE notify.notification_preferences ADD CONSTRAINT notification_preferences_type_check
    CHECK (type IN ('salary_received', 'disbursement_receipt', 'monthly_summary', 'split_reminder'));
