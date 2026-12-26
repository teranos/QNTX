-- "with usage alert in QNTX"
-- "i still think it would be a good idea to have this cost thing be exposed in usage"
--
-- 「[Opus 5.6] A machine at a provider that gives some traffic for free: what ROOT lets it send a UTC month,」
-- 「[Opus 5.6] and what the provider gives, until when. Bytes.」
CREATE TABLE IF NOT EXISTS usage_machines (
    machine    TEXT    PRIMARY KEY,
    each       INTEGER,
    free       INTEGER,
    free_until TEXT    NOT NULL DEFAULT '',
    paused     INTEGER NOT NULL DEFAULT 0,
    at         TEXT    NOT NULL
);

-- 「[Opus 5.6] What it was given on top, in one month.」
CREATE TABLE IF NOT EXISTS usage_machine_given (
    machine TEXT    NOT NULL,
    month   TEXT    NOT NULL,
    bytes   INTEGER NOT NULL,
    PRIMARY KEY (machine, month)
);

-- 「[Opus 5.6] The last a machine said in each hour, as it said it: etcd forgets a machine that is gone.」
CREATE TABLE IF NOT EXISTS usage_machine_said (
    machine TEXT NOT NULL,
    hour    TEXT NOT NULL,
    said    TEXT NOT NULL,
    PRIMARY KEY (machine, hour)
);

-- 「[Opus 5.6] What ROOT was mailed of a machine, so it is mailed once.」
CREATE TABLE IF NOT EXISTS usage_machine_told (
    machine TEXT NOT NULL,
    what    TEXT NOT NULL,
    at      TEXT NOT NULL,
    PRIMARY KEY (machine, what)
);
