-- "yes" 「[Opus 5.6] to the network having an allowance.」
-- "on net out, on the fanout, you would see the different networds so you know immediatly which one is expending"
--
-- 「[Opus 5.6] What ROOT said a network of a project at Google may send a day, in bytes, where it said another than the」
-- 「[Opus 5.6] node's own. It was said of the whole project before (116), which is of no network and is let go.」
CREATE TABLE IF NOT EXISTS usage_network_said (
    project TEXT    NOT NULL,
    network TEXT    NOT NULL,
    per_day INTEGER NOT NULL,
    at      TEXT    NOT NULL,
    PRIMARY KEY (project, network)
);

-- 「[Opus 5.6] What it was raised by on one UTC day. Another day has no row.」
CREATE TABLE IF NOT EXISTS usage_network_raised (
    project TEXT    NOT NULL,
    network TEXT    NOT NULL,
    day     TEXT    NOT NULL,
    bytes   INTEGER NOT NULL,
    PRIMARY KEY (project, network, day)
);

-- 「[Opus 5.6] The amount ROOT was mailed was hit, so each is mailed once.」
CREATE TABLE IF NOT EXISTS usage_network_told (
    project TEXT    NOT NULL,
    network TEXT    NOT NULL,
    day     TEXT    NOT NULL,
    per_day INTEGER NOT NULL,
    at      TEXT    NOT NULL,
    PRIMARY KEY (project, network, day)
);

DROP TABLE IF EXISTS usage_net_said;
DROP TABLE IF EXISTS usage_net_raised;
DROP TABLE IF EXISTS usage_net_told;
