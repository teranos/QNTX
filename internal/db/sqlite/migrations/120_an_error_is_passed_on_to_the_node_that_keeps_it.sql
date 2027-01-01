-- "that's like where errors end up. No matter what like node you address."
--
-- 「[Opus 5.6] How many of count this node passed on to the node that keeps errors. What is over waits,」
-- 「[Opus 5.6] and goes with the next pass. Every error kept before was sent by the way there was then.」
ALTER TABLE errors_kept ADD COLUMN passed_on INTEGER NOT NULL DEFAULT 0;
UPDATE errors_kept SET passed_on = count;
