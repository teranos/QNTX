-- "The job store moves into ats-sqlite, with the payload written once and a small status row that gets updated."
--
-- 「[Opus 5.5] SQLite rewrites a whole row, overflow pages and all, on any UPDATE of it. A」
-- 「[Opus 5.5] forward's row held its webhook body (9.6–76 KB on q), so each status change」
-- 「[Opus 5.5] wrote the body again: 61,832 bytes of WAL for one on q (2026-12-13).」
CREATE TABLE IF NOT EXISTS async_ix_job_payloads (
    job_id TEXT PRIMARY KEY REFERENCES async_ix_jobs(id) ON DELETE CASCADE,
    payload TEXT NOT NULL
);

INSERT INTO async_ix_job_payloads (job_id, payload)
    SELECT id, payload FROM async_ix_jobs WHERE payload IS NOT NULL;

-- 「[Opus 5.5] 096's index named the column; the payloads table holds only bodies still kept.」
DROP INDEX IF EXISTS idx_async_ix_jobs_handler_holding_payload;
ALTER TABLE async_ix_jobs DROP COLUMN payload;
