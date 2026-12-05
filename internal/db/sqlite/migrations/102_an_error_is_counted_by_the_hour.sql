-- "when opened i want to see the event timeline (as a wide sparkline)"
--
-- 「[Opus 5.5] How often each error in errors_kept was seen, hour by hour, in UTC. Written」
-- 「[Opus 5.5] by server/errors_kept.go; an hour goes with its error, or 7 days after it was.」
CREATE TABLE IF NOT EXISTS errors_kept_hours (
    key   TEXT    NOT NULL,
    hour  TEXT    NOT NULL,
    count INTEGER NOT NULL,
    PRIMARY KEY (key, hour)
);
