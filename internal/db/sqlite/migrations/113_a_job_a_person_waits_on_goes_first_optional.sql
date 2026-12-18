-- "results streaming in real-time"
-- 「[Opus 5.5] A job a person waits on as it runs (pulse/async Job.Waited) is taken before every」
-- 「[Opus 5.5] job nobody waits on (store.go OldestQueued), read in order from this index.」
--
-- 「[Opus 5.5] K ran this as 103, before main's 103 was another. The column is there and this fails,」
-- 「[Opus 5.5] which an optional migration may.」
ALTER TABLE async_ix_jobs ADD COLUMN waited INTEGER NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS idx_async_ix_jobs_waited ON async_ix_jobs(status, waited, updated_at);
