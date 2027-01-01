-- "so it could be an id we later look up in QNTX Errors and sentry."
--
-- 「[Opus 5.6] Every id an error was shown under, and the row of errors_kept it is: a row keeps its latest Error」
-- 「[Opus 5.6] alone. passed_on is 1 once the node that keeps errors has the id too.」
CREATE TABLE IF NOT EXISTS errors_kept_ids (
    id TEXT PRIMARY KEY,
    key TEXT NOT NULL,
    at TEXT NOT NULL,
    passed_on INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS errors_kept_ids_of ON errors_kept_ids (key, passed_on);
