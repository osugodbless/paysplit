ALTER TABLE auth.users
    DROP CONSTRAINT users_country_phone_pair,
    DROP COLUMN phone,
    DROP COLUMN country;
