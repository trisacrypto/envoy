-- Normalize user email addresses so that they are stored lowercase and are unique
-- regardless of case. The application normalizes emails before storing them and the
-- NOCASE index ensures case-insensitive lookups and uniqueness in the database.
--
-- NOTE: if two existing users have emails that differ only by case, this migration
-- will fail on the unique constraint and the duplicate users must be resolved manually.
BEGIN;

UPDATE users SET email=LOWER(TRIM(email)) WHERE email <> LOWER(TRIM(email));

CREATE UNIQUE INDEX IF NOT EXISTS idx_users_email_nocase ON users (email COLLATE NOCASE);

COMMIT;
