-- "we own errors, not sentry"
-- "this table should be able to empty. like, tokens, or schedules"
-- "dleeting is about i want errors to go"
--
-- 「[Opus 5.5] One row per different error the node answered with: the last Error of it,」
-- 「[Opus 5.5] how often, and when it was first and last seen. Written by server/errors_kept.go;」
-- 「[Opus 5.5] a row goes 7 days after it was last seen, or when it is deleted.」
CREATE TABLE IF NOT EXISTS errors_kept (
    key        TEXT    PRIMARY KEY,
    error      TEXT    NOT NULL,
    count      INTEGER NOT NULL,
    first_seen TEXT    NOT NULL,
    last_seen  TEXT    NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_errors_kept_last_seen ON errors_kept(last_seen);
