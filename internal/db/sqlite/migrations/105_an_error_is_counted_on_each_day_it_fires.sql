-- "With rows of most frequently firing errors"
-- 「[Opus 5.5] How often each kept error fired on one UTC day. errors_kept.count is since first_seen, so it」
-- 「[Opus 5.5] cannot say what fires most today; this can. A day goes with its error, or errorsKeptFor after it.」
CREATE TABLE IF NOT EXISTS errors_kept_days (
    key   TEXT    NOT NULL,
    day   TEXT    NOT NULL,
    count INTEGER NOT NULL,
    PRIMARY KEY (key, day)
);
CREATE INDEX IF NOT EXISTS idx_errors_kept_days_day ON errors_kept_days(day);
