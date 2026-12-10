-- Reverse Model B: lift the identity columns back onto `accounts` (using the
-- default profile's values) and re-key `profile_keys` back to account_id.
-- NOTE: with more than one profile per account the data cannot round-trip
-- faithfully; non-default profiles' bindings are lost on rollback.

ALTER TABLE `accounts`
  ADD COLUMN `mojang_uuid` varchar(32) CHARACTER SET ascii COLLATE ascii_bin DEFAULT NULL,
  ADD COLUMN `mbe` tinyint(1) NOT NULL DEFAULT 0,
  ADD COLUMN `skin_sync` tinyint(1) NOT NULL DEFAULT 1,
  ADD COLUMN `skin_sync_mark` varchar(128) DEFAULT NULL;

UPDATE `accounts` a
JOIN `profiles` p ON p.account_id = a.id AND p.is_default = 'yes'
SET a.mojang_uuid = p.mojang_uuid,
    a.mbe = p.mbe,
    a.skin_sync = p.skin_sync,
    a.skin_sync_mark = p.skin_sync_mark;

ALTER TABLE `accounts`
  ADD UNIQUE KEY `uk_accounts_mojang_uuid` (`mojang_uuid`);

ALTER TABLE `profile_keys`
  DROP FOREIGN KEY `profile_keys_ibfk_2`,
  DROP INDEX `uk_profile_keys_profile_id`,
  ADD COLUMN `account_id` int AFTER `id`;

UPDATE `profile_keys` pk
JOIN `profiles` p ON p.id = pk.profile_id
SET pk.account_id = p.account_id;

ALTER TABLE `profile_keys`
  MODIFY COLUMN `account_id` int NOT NULL,
  DROP COLUMN `profile_id`,
  ADD UNIQUE KEY `uk_profile_keys_account_id` (`account_id`),
  ADD CONSTRAINT `profile_keys_ibfk_1` FOREIGN KEY (`account_id`) REFERENCES `accounts` (`id`) ON DELETE CASCADE;

ALTER TABLE `profiles`
  DROP INDEX `idx_profiles_account_default`,
  DROP INDEX `uk_profiles_mojang_uuid`,
  DROP COLUMN `mojang_uuid`,
  DROP COLUMN `mbe`,
  DROP COLUMN `skin_sync`,
  DROP COLUMN `skin_sync_mark`,
  DROP COLUMN `is_default`;
