-- "Alert on new."
-- "On recurring, alert once more in 3h, then again in 24h then again in 72h, and a last time in one week."
--
-- 「[Opus 5.5] One row per error of errors_kept the island alerted of: when it first did, how many times,」
-- 「[Opus 5.5] and when last. Read and written by server/phones_insights.go. An error whose errors_kept row」
-- 「[Opus 5.5] went and came back (first_seen after first_alerted) is new again.」
CREATE TABLE IF NOT EXISTS errors_alerted (
    key           TEXT    PRIMARY KEY,
    first_alerted TEXT    NOT NULL,
    alerts        INTEGER NOT NULL,
    last_alerted  TEXT    NOT NULL
);

-- 「[Opus 5.5] What the node kept before this alerts as recurring, not as new: as if alerted when last seen.」
INSERT OR IGNORE INTO errors_alerted (key, first_alerted, alerts, last_alerted)
    SELECT key, first_seen, 1, last_seen FROM errors_kept;
