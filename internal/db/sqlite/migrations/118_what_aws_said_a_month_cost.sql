-- 「[Opus 5.6] What the budget at AWS said its month had cost, as first and as last read of each day: AWS says the month」
-- 「[Opus 5.6] only, so a day is what the month grew by. day is the day AWS last counted, by UTC, and not when it was asked.」
CREATE TABLE IF NOT EXISTS usage_aws_read (
    account TEXT NOT NULL,
    day     TEXT NOT NULL,
    first   REAL NOT NULL,
    last    REAL NOT NULL,
    PRIMARY KEY (account, day)
);
