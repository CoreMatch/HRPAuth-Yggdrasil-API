-- A deleted profile keeps its UUID as its primary key. Once purged, account_id
-- and name are cleared so the reservation cannot retain ownership or a name.
ALTER TABLE `profiles`
  MODIFY COLUMN `account_id` int DEFAULT NULL,
  MODIFY COLUMN `name` varchar(30) COLLATE utf8mb4_unicode_ci DEFAULT NULL,
  ADD COLUMN `deleted_at` datetime(3) DEFAULT NULL,
  ADD KEY `idx_profiles_deleted_at` (`deleted_at`);
