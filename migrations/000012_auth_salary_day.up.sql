-- The day of the month the user expects salary. An estimate only.
ALTER TABLE auth.users ADD COLUMN salary_day smallint CHECK (salary_day BETWEEN 1 AND 31);
