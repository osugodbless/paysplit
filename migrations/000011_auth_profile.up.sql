-- Profile: country (ISO 3166-1 alpha-2) and phone (E.164), set together.
ALTER TABLE auth.users
    ADD COLUMN country text CHECK (country ~ '^[A-Z]{2}$'),
    ADD COLUMN phone   text CHECK (phone ~ '^\+[1-9][0-9]{6,14}$'),
    ADD CONSTRAINT users_country_phone_pair CHECK ((country IS NULL) = (phone IS NULL));
