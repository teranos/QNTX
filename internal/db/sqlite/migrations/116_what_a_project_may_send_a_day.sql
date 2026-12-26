-- "i want that but for Net, Net Egress in this case,"
-- "and be able to increase what i think is ok daily to be increased, or we hit it and that is also fine, but would warrant an alert."
--
-- 「[Opus 5.6] What ROOT said a project at Google may send a day, in bytes, where it said another than the node's own.」
CREATE TABLE IF NOT EXISTS usage_net_said (
    project TEXT    PRIMARY KEY,
    per_day INTEGER NOT NULL,
    at      TEXT    NOT NULL
);

-- 「[Opus 5.6] What it was raised by on one UTC day. Another day has no row.」
CREATE TABLE IF NOT EXISTS usage_net_raised (
    project TEXT    NOT NULL,
    day     TEXT    NOT NULL,
    bytes   INTEGER NOT NULL,
    PRIMARY KEY (project, day)
);

-- 「[Opus 5.6] The amount ROOT was mailed was hit, so each is mailed once.」
CREATE TABLE IF NOT EXISTS usage_net_told (
    project TEXT    NOT NULL,
    day     TEXT    NOT NULL,
    per_day INTEGER NOT NULL,
    at      TEXT    NOT NULL,
    PRIMARY KEY (project, day)
);
