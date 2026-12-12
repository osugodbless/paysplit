DROP TABLE kyc.identity_attempts;
DROP INDEX kyc.profiles_identity_hash_key;
ALTER TABLE kyc.profiles DROP COLUMN identity_hash;
