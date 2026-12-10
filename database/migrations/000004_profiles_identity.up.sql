-- Model B: one Core user -> one account -> N player profiles.
-- The premium identity (mojang_uuid / mbe / skin_sync / skin_sync_mark) moves
-- from `accounts` DOWN to `profiles`; every profile is exactly one character
-- with its own Mojang binding. `is_default` marks the account's default
-- profile (exactly one 'yes' per account; maintained by the application).
-- `profile_keys` (chat signing) is re-keyed from account_id to profile_id.

ALTER TABLE `profiles`
  ADD COLUMN `mojang_uuid` varchar(32) CHARACTER SET ascii COLLATE ascii_bin DEFAULT NULL COMMENT 'bound official Mojang uuid for THIS profile; NULL = unbound',
  ADD COLUMN `mbe` tinyint(1) NOT NULL DEFAULT 0 COMMENT '1 = Mojang bind window open for this profile',
  ADD COLUMN `skin_sync` tinyint(1) NOT NULL DEFAULT 1 COMMENT '1 = mirror the bound official skin automatically, 0 = never touch textures',
  ADD COLUMN `skin_sync_mark` varchar(128) DEFAULT NULL COMMENT 'last successful sync: <mojang_uuid>:<texture hash|default>; NULL = never synced',
  ADD COLUMN `is_default` enum('yes','no') NOT NULL DEFAULT 'no' COMMENT 'account default profile; exactly one yes per account';

-- Backfill: historically profiles were 1:1 with accounts, so each profile
-- simply inherits its account's identity values.
UPDATE `profiles` p
JOIN `accounts` a ON p.account_id = a.id
SET p.mojang_uuid = a.mojang_uuid,
    p.mbe = a.mbe,
    p.skin_sync = a.skin_sync,
    p.skin_sync_mark = a.skin_sync_mark;

-- Backfill defaults: the first profile (natural order by id) of each account
-- becomes the default; the backfill above guarantees every account had one.
UPDATE `profiles` p
JOIN (
  SELECT account_id, MIN(id) AS min_id FROM `profiles` GROUP BY account_id
) t ON p.account_id = t.account_id AND p.id = t.min_id
SET p.is_default = 'yes';

ALTER TABLE `profiles`
  ADD UNIQUE KEY `uk_profiles_mojang_uuid` (`mojang_uuid`),
  ADD KEY `idx_profiles_account_default` (`account_id`, `is_default`);

-- Re-key profile_keys: account_id -> profile_id (the key now signs for the
-- default profile of the account it used to belong to).
ALTER TABLE `profile_keys`
  ADD COLUMN `profile_id` varchar(32) COLLATE utf8mb4_unicode_ci DEFAULT NULL;

UPDATE `profile_keys` pk
JOIN `profiles` p ON p.account_id = pk.account_id AND p.is_default = 'yes'
SET pk.profile_id = p.id;

ALTER TABLE `profile_keys`
  DROP FOREIGN KEY `profile_keys_ibfk_1`,
  DROP INDEX `uk_profile_keys_account_id`,
  DROP COLUMN `account_id`,
  MODIFY COLUMN `profile_id` varchar(32) COLLATE utf8mb4_unicode_ci NOT NULL,
  ADD UNIQUE KEY `uk_profile_keys_profile_id` (`profile_id`),
  ADD CONSTRAINT `profile_keys_ibfk_2` FOREIGN KEY (`profile_id`) REFERENCES `profiles` (`id`) ON DELETE CASCADE;

-- Retire the account-level identity columns.
ALTER TABLE `accounts`
  DROP INDEX `uk_accounts_mojang_uuid`,
  DROP COLUMN `mojang_uuid`,
  DROP COLUMN `mbe`,
  DROP COLUMN `skin_sync`,
  DROP COLUMN `skin_sync_mark`;
