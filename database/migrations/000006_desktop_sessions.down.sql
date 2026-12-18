DELETE FROM `tokens` WHERE desktop_family IS NOT NULL;
ALTER TABLE `tokens` DROP COLUMN desktop_family;
DELETE FROM `sessions` WHERE desktop_family IS NOT NULL;
ALTER TABLE `sessions` DROP COLUMN desktop_family;
