-- Asked: should I write that catch-up migration for main, so K gets main's 103 and 104 when it moves to main?
-- "yes"
--
-- 「[Opus 5.5] The same for 110: k ran the index migration under that number on 2026-12-13, so there」
-- 「[Opus 5.5] main's own 110 counts as run. Where it did run, every statement here finds what it would」
-- 「[Opus 5.5] make.」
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
