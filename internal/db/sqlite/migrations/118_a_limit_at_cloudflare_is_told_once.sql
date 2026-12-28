-- "and i wish Cloudflare has a usage section in QNTX Usage, becaseu this isnt working for me"
--
-- 「[Opus 5.6] The UTC day ROOT was mailed that a limit at Cloudflare does not last, so each is mailed once a day.」
CREATE TABLE IF NOT EXISTS usage_cloudflare_told (
    name TEXT NOT NULL,
    day  TEXT NOT NULL,
    at   TEXT NOT NULL,
    PRIMARY KEY (name, day)
);
