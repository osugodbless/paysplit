-- Adds the split and transfer notices to the notification types.

ALTER TABLE notify.notifications DROP CONSTRAINT notifications_type_check;
ALTER TABLE notify.notifications ADD CONSTRAINT notifications_type_check
    CHECK (type IN ('welcome', 'verification_result', 'salary_received', 'disbursement_receipt',
                    'transfer_failed', 'monthly_summary', 'security_alert', 'email_verification',
                    'password_reset', 'split_executed', 'split_insufficient_funds', 'transfer_retrying'));
