-- "did i mention like a ceiling per repo that is there by default? like 3.00 per week ?"
-- "so i have good control over where i allocate spend to, given a week."
--
-- 「[Fable 5.2] What each repository may be billed a week, in cents, where ROOT said another than the node's own.」
CREATE TABLE IF NOT EXISTS usage_limits (
    name  TEXT    PRIMARY KEY,
    cents INTEGER NOT NULL,
    at    TEXT    NOT NULL
);

-- "and when i press +0.50, that project limit for that week becomes 3.50"
-- 「[Fable 5.2] What was given a repository on top, in the week that began on this Monday. Another week has no row.」
CREATE TABLE IF NOT EXISTS usage_given (
    repo  TEXT    NOT NULL,
    week  TEXT    NOT NULL,
    cents INTEGER NOT NULL,
    PRIMARY KEY (repo, week)
);

-- "and when you press pause, it stays yellow until its limit reset."
-- 「[Fable 5.2] A repository at its ceiling, since when, and whether ROOT pressed Pause on it.」
CREATE TABLE IF NOT EXISTS usage_hits (
    repo   TEXT    NOT NULL,
    week   TEXT    NOT NULL,
    at     TEXT    NOT NULL,
    paused INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (repo, week)
);

-- 「[Fable 5.2] Each workflow the node switched off to hold a repository at its ceiling: these, and no other,」
-- 「[Fable 5.2] are switched on again. One a person switched off themselves has no row and stays off.」
CREATE TABLE IF NOT EXISTS usage_held (
    repo     TEXT    NOT NULL,
    workflow INTEGER NOT NULL,
    name     TEXT    NOT NULL,
    at       TEXT    NOT NULL,
    PRIMARY KEY (repo, workflow)
);

-- 「[Fable 5.2] Each job that ran on a machine GitHub bills for: the hours a line is drawn of, and what drives a」
-- 「[Fable 5.2] repository's bill. What it cost is GitHub's bill, never this. A row goes after 40 days.」
CREATE TABLE IF NOT EXISTS usage_jobs (
    id      INTEGER PRIMARY KEY,
    repo    TEXT    NOT NULL,
    name    TEXT    NOT NULL,
    os      TEXT    NOT NULL,
    ended   TEXT    NOT NULL,
    minutes INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_usage_jobs_ended ON usage_jobs(ended);
