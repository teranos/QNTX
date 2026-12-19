-- "what i want is for qntx to be better owner of timing based metrics as well, spans"
-- "just make it so we also keep spans for some time in qntx"
-- "just like how we keep errors"
-- "and it can just be qntx-native idea of spants following what sentry and otel gives us."
--
-- 「[Opus 5.5] One row per span the node ended, as OpenTelemetry says it: its trace and span id, its」
-- 「[Opus 5.5] parent, what it did, when it started and ended, and how it ended. Written by」
-- 「[Opus 5.5] server/spans_kept.go; a row goes 7 days after its span ended, or when it is deleted.」
CREATE TABLE IF NOT EXISTS spans_kept (
    trace_id       TEXT    NOT NULL,
    span_id        TEXT    NOT NULL,
    parent_span_id TEXT    NOT NULL,
    name           TEXT    NOT NULL,
    kind           TEXT    NOT NULL,
    started        TEXT    NOT NULL,
    ended          TEXT    NOT NULL,
    took_ns        INTEGER NOT NULL,
    status         TEXT    NOT NULL,
    status_message TEXT    NOT NULL,
    attributes     TEXT    NOT NULL,
    PRIMARY KEY (trace_id, span_id)
);
CREATE INDEX IF NOT EXISTS idx_spans_kept_ended ON spans_kept(ended);
