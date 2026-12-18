-- Asked: should I write that catch-up migration for main, so K gets main's 103 and 104 when it moves to main?
-- "yes"
--
-- 「[Opus 5.5] What main's 103 and 104 create, for a store that recorded those numbers for others.」
-- 「[Opus 5.5] Where they ran, every statement here finds what it would make.」
CREATE TABLE IF NOT EXISTS errors_alerted (
    key           TEXT    PRIMARY KEY,
    first_alerted TEXT    NOT NULL,
    alerts        INTEGER NOT NULL,
    last_alerted  TEXT    NOT NULL
);

-- 「[Opus 5.5] As 103 did: what was kept before alerts as recurring. Only into an empty table, so a」
-- 「[Opus 5.5] store where 103 ran keeps alerting as new what came since.」
INSERT OR IGNORE INTO errors_alerted (key, first_alerted, alerts, last_alerted)
    SELECT key, first_seen, 1, last_seen FROM errors_kept
    WHERE NOT EXISTS (SELECT 1 FROM errors_alerted);

CREATE INDEX IF NOT EXISTS idx_errors_to_sentry_source_day ON errors_to_sentry(source, day);

CREATE TABLE IF NOT EXISTS sentry_day_raised (
    project TEXT    NOT NULL,
    day     TEXT    NOT NULL,
    by      INTEGER NOT NULL,
    PRIMARY KEY (project, day)
);
