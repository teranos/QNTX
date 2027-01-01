-- "so it could be an id we later look up in QNTX Errors and sentry."
--
-- 「[Opus 5.6] What was kept before ids were: its row still has the last one it was shown under.」
INSERT OR IGNORE INTO errors_kept_ids (id, key, at)
SELECT json_extract(error, '$.id'), key, last_seen FROM errors_kept
WHERE json_valid(error) AND COALESCE(json_extract(error, '$.id'), '') <> '';
