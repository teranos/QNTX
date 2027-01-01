-- "that's like where errors end up. No matter what like node you address."
--
-- 「[Opus 5.6] passed_on is how many of count this node passed on to the node that keeps errors. What is」
-- 「[Opus 5.6] over waits, and passing of it goes as the event passing_as until that was taken. said_at is the」
-- 「[Opus 5.6] line of code it is keyed by. Every error kept before was sent by the way there was then.」
ALTER TABLE errors_kept ADD COLUMN passed_on INTEGER NOT NULL DEFAULT 0;
ALTER TABLE errors_kept ADD COLUMN passing INTEGER NOT NULL DEFAULT 0;
ALTER TABLE errors_kept ADD COLUMN passing_as TEXT NOT NULL DEFAULT '';
ALTER TABLE errors_kept ADD COLUMN said_at TEXT NOT NULL DEFAULT '';
UPDATE errors_kept SET passed_on = count;

-- 「[Opus 5.6] The events other nodes passed on and this one took, so one sent again is not counted again.」
CREATE TABLE IF NOT EXISTS errors_taken_in (
    id TEXT PRIMARY KEY,
    at TEXT NOT NULL
);
