-- "but we dont need ot keep them forever"
-- "i guess so"
--
-- 「[Opus 5.5] One row per delivery and the node it is forwarded to. The body is kept while」
-- 「[Opus 5.5] the forward waits, and let go once the far node took it, refused it, or」
-- 「[Opus 5.5] forwardKeptFor passed; the row without its body stays three days, as long as」
-- 「[Opus 5.5] GitHub redelivers, and goes. Forwards were async_ix_jobs rows kept 7 days: on」
-- 「[Opus 5.5] q 140,285 of its 152,300 jobs, and a sweep that read 1,000 of them a minute.」
CREATE TABLE IF NOT EXISTS github_forwards (
    delivery   TEXT    NOT NULL,
    target     TEXT    NOT NULL,
    event      TEXT    NOT NULL,
    signature  TEXT    NOT NULL,
    body       BLOB,
    state      TEXT    NOT NULL,
    error      TEXT    NOT NULL DEFAULT '',
    tries      INTEGER NOT NULL DEFAULT 0,
    created_at TEXT    NOT NULL,
    settled_at TEXT,
    PRIMARY KEY (delivery, target)
);
CREATE INDEX IF NOT EXISTS idx_github_forwards_waiting ON github_forwards(target, created_at) WHERE state = 'waiting';
CREATE INDEX IF NOT EXISTS idx_github_forwards_settled ON github_forwards(settled_at) WHERE state != 'waiting';
