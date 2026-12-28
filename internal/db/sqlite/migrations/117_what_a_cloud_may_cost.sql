-- 「[Opus 5.6] The most ROOT said a project at a cloud may cost a day, a week or a month, in dollars. No project is who」
-- 「[Opus 5.6] is billed there. Google's are not here: the node keeps those as lines of its own.」
CREATE TABLE IF NOT EXISTS usage_rate_said (
    cloud   TEXT NOT NULL,
    project TEXT NOT NULL,
    per     TEXT NOT NULL,
    amount  REAL NOT NULL,
    at      TEXT NOT NULL,
    PRIMARY KEY (cloud, project, per)
);
