ALTER TABLE `tokens` ADD COLUMN desktop_family CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NULL;
ALTER TABLE `sessions` ADD COLUMN desktop_family CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NULL;
