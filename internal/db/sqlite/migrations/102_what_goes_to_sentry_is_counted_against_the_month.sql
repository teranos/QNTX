-- "Sentry takes at most 2K errors per month"
-- "QNTX can know about this and be more efficient and prioritise when we need to prioritise"
--
-- 「[Opus 5.5] One row per different error offered to Sentry in a UTC day: how much it matters,」
-- 「[Opus 5.5] and whether it was sent or held back. Written by server/errors_sentry.go; a row」
-- 「[Opus 5.5] goes 40 days after it was offered.」
CREATE TABLE IF NOT EXISTS errors_to_sentry (
    key      TEXT    NOT NULL,
    day      TEXT    NOT NULL,
    at       TEXT    NOT NULL,
    priority INTEGER NOT NULL,
    sent     INTEGER NOT NULL,
    PRIMARY KEY (key, day)
);
CREATE INDEX IF NOT EXISTS idx_errors_to_sentry_at ON errors_to_sentry(at);
