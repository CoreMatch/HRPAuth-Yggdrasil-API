-- Fail before dropping the deletion state if any UUID has been scheduled or
-- reserved. MySQL validates the check against the existing rows.
ALTER TABLE `profiles`
  ADD CONSTRAINT `chk_profiles_no_deleted_rows` CHECK (`deleted_at` IS NULL);

ALTER TABLE `profiles`
  DROP CONSTRAINT `chk_profiles_no_deleted_rows`,
  DROP KEY `idx_profiles_deleted_at`,
  DROP COLUMN `deleted_at`,
  MODIFY COLUMN `account_id` int NOT NULL,
  MODIFY COLUMN `name` varchar(30) COLLATE utf8mb4_unicode_ci NOT NULL;
