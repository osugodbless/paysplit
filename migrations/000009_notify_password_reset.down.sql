-- Reset notices expire within minutes, so dropping them loses nothing.
DELETE FROM notify.email_outbox
    WHERE notification_id IN (SELECT id FROM notify.notifications WHERE type = 'password_reset');
DELETE FROM notify.notifications WHERE type = 'password_reset';

ALTER TABLE notify.notifications DROP CONSTRAINT notifications_type_check;
ALTER TABLE notify.notifications ADD CONSTRAINT notifications_type_check
    CHECK (type IN ('welcome', 'verification_result', 'salary_received', 'disbursement_receipt',
                    'transfer_failed', 'monthly_summary', 'security_alert', 'email_verification'));
