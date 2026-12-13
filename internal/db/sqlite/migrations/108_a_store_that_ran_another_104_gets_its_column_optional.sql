-- Asked: should I write that catch-up migration for main, so K gets main's 103 and 104 when it moves to main?
-- "yes"
--
-- 「[Opus 5.5] A migration is known by its number. K ran dev-qpsk-stack's 103 and 104, so main's 103」
-- 「[Opus 5.5] and 104 never run there. This is 104's column; where 104 ran, the column is there and」
-- 「[Opus 5.5] this fails, which an optional migration may.」
ALTER TABLE errors_to_sentry ADD COLUMN source TEXT NOT NULL DEFAULT '';
