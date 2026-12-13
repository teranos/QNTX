-- "Set daily limit of 100 errors for the island per day owned by QNTX"
-- 「[Opus 5.5] Who made an error offered to Sentry, so each project's day is counted against its own cap.」
ALTER TABLE errors_to_sentry ADD COLUMN source TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_errors_to_sentry_source_day ON errors_to_sentry(source, day);

-- "make it so I can increase the cap by 10 in the live activity"
-- "That cap resets the next day"
-- 「[Opus 5.5] How much a project's cap was raised on one UTC day; another day has no row, so its cap is whole.」
CREATE TABLE IF NOT EXISTS sentry_day_raised (
    project TEXT    NOT NULL,
    day     TEXT    NOT NULL,
    by      INTEGER NOT NULL,
    PRIMARY KEY (project, day)
);
