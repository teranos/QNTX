-- "Tapping a project expands it"
-- "In the expanded row, you can either pause sending to sentry for that project, set a different daily cap, add 10 to the current daily cap"
-- 「[Opus 5.5] What ROOT said of a Sentry project in the Sentry day element: its cap a day from now on, where」
-- 「[Opus 5.5] NULL leaves am.toml's, and whether the node sends it nothing until resumed.」
CREATE TABLE IF NOT EXISTS sentry_project_said (
    project TEXT    PRIMARY KEY,
    per_day INTEGER,
    paused  INTEGER NOT NULL DEFAULT 0,
    at      TEXT    NOT NULL
);
