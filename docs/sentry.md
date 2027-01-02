# Sentry

The console is for whoever is at the machine. So is the log file. Sentry is for
when nobody is.

A node running somewhere else writes everything it has always written, to the
same two places. Sentry is a third sink teed onto the global logger, next to the
file. No call site says "Sentry", no package imports it, and turning it off is
one empty string in `am.toml`.

## What turns it on

`[sentry] dsn` in `am.toml`. Empty is off and nothing else in the section is
read. `am.example.toml` carries the section with every field and its default.

The node says on its first line that logs are leaving, with the environment, the
release and the level. Logs leaving the machine is something the operator is told,
not something they find out from a bill.

## What leaves

Every zap entry at or above `min_level`, with its fields as attributes, its
logger name, and its caller. Every field, as it was written.

Nothing is replaced on the way out. A value on a log line is already in the
console, the file and journald, so replacing it at this one sink stops one
reader, leaves the value in three places, and makes the node describe itself
falsely. If it should not leave, keep it off the line.

Request bodies, headers and cookies never leave: `SendDefaultPII` is off.

## Logs and issues

"sacred-error should be the main owner of what we see as an error, the way an end user would experience it."
"and what get's sent to sentry or anything else , is the user experience of an error,"
"something that makes it easy for us to see and fix, because the experience being bad is immediatly clear and why"

「[Opus 5.5] sacred-error starts the node's Sentry client, and an issue is raised there」
「[Opus 5.5] alone (`errors.Shown`): the Error a person was answered with, over HTTP」
「[Opus 5.5] (a 5xx other than 503) or over the websocket, as they saw it, once by the id」
「[Opus 5.5] they were shown, within the node's own budget a day. Every log line, at」
「[Opus 5.5] error too, is a log line. A test fails when anything in QNTX calls Sentry's」
「[Opus 5.5] capture itself.」

An issue is grouped across occurrences, counted, and — when a field carries the
error itself — carries the stack of where it came from. That last part is why
the error goes in as an error and not as a string.


## 「[Opus 5.6] One node keeps errors」

"that's like where errors end up. No matter what like node you address."

"We don't want to send to Sentry directly if Q is down."

「[Opus 5.6] The node whose `am.toml` has a `[sentry.projects]` keeps the errors of every node, and says」
「[Opus 5.6] `errors` on its card. Every other node takes an error at `ix/sentry` the same, writes it to its」
「[Opus 5.6] own `errors_kept`, and passes it on each minute to its primary, or to the peer whose card says it」
「[Opus 5.6] keeps errors, with how often it was seen since and when. What is not taken waits there, for the」
「[Opus 5.6] seven days a row stays. Such a node sends Sentry no error itself; its logs and spans go as before.」

「[Opus 5.6] `/api/errors` and `/api/sentry/day` answer the same on any node. Deleting, +10, pausing and a」
「[Opus 5.6] cap are done at the node that keeps errors: another node's word of who asks is not enough there.」

"so it could be an id we later look up in QNTX Errors and sentry."

「[Opus 5.6] `/api/errors/<id>` is the error a person was shown under that id, every id it was ever shown」
「[Opus 5.6] under included. An id a node does not have is answered with the node that keeps errors.」

「[Opus 5.6] A node whose own `dsn` is another node's `ix/sentry` sends its errors there under the name in」
「[Opus 5.6] that DSN, and does not pass them on a second time.」

## Issues are capped, and kept in QNTX

"WE DONT NEED TO SEND 3000 ERRORS"

"WE NEED TO CAP THE AMOUNT OR ERRORS SENT TO SENTRY AND TRACK IT IN QNTX."

"WE NEED OUR OWN ABSTRACTION AND TRACKING OF THIS IN CASE WE DO HIT SENTRY LIMIT, SO WE NEVER REALLY LOST OBS"

On 2026-11-11 one unreachable forward target raised 3,103 of the 3,107 issue
events `qntx-go` sent that day. Every delivery carries its own `delivery` id, so
no two lines were identical and `CollectRepeats` folded none of them.

An issue is its level, logger, caller, message and `plugin` field: the fields
that differ per occurrence do not make a new one. Within a UTC day an issue is
raised on its 1st, 4th, 16th, 64th… occurrence, and the node raises at most
`issuesPerDay` issues in all (`internal/logger/issues.go`). The log line ships
every time either way.

Every error the node logs is counted in its ledger whether or not Sentry is on,
raised or withheld, and the ledger is written to the operational db's
`issues_seen` table every minute: a row per issue per UTC day, with its
occurrences, how many were raised to Sentry, when it was first and last seen,
and the last error it carried. What Sentry did not get is in that table.

「[Opus 5.6] How many errors and spans Sentry takes in a month is read from the table on its pricing page, at the plan」
「[Opus 5.6] `[sentry] plan` names (`server/sentry_plan.go`), once a day. Until the page was read once, nothing is held」
「[Opus 5.6] back for the month; each project's cap a day stands.」

## Writing a line worth having

The instrumentation ships what you already write. What arrives is only as good
as what you wrote.

### Fields, not sentences

```go
// The message is the group. Every namespace becomes its own issue, and none of
// them can be searched by namespace.
logger.Errorf("failed to open the store for %s", ns)

// One group. The namespace is an attribute you can filter the stream by.
logger.Errorw("failed to open the store", "namespace", ns)
```

### The error goes in as an error

```go
// The issue groups on the message and carries no stack. What arrives is a
// string that happens to contain an error.
logger.Errorw("failed to open the store", "error", err.Error())

// The issue groups on the error and carries the stack that github.com/teranos/sacred-error
// put on it at the point it was wrapped.
logger.Errorw("failed to open the store", "namespace", ns, "error", err)
```

### Name the logger

```go
// Every entry from this store carries logger=store, and the issues raised from
// it are taggable and assignable by it.
log := logger.Logger.Named("store")
log.Warnw("write lock held longer than expected", "held", time.Since(since))
```

### Say which one

The rule the rest of QNTX already runs on. If a URL, a path, an ID or a status
code is in scope, it belongs in the entry — a log that arrives from another
machine is the only account of what happened there.

```go
logger.Errorw("the store refused the write",
    "namespace", ns,
    "location", loc,
    "attestations", len(batch),
    "error", err)
```

### Level means what it says

`Error` means someone should look. `Warn` means the node handled it and would
rather it stopped happening. A refusal that the node is designed to answer with
is neither — it is `Info`, and it is the node working.

### A credential is not on the line at all

```go
// This ships the token, to Sentry and to the console and to journald.
logger.Infow(fmt.Sprintf("minted %s", token))

// So does this. Naming the field changes nothing about where the value goes.
logger.Infow("minted", "access_token", token, "namespace", ns)

// Say that it happened and which one it was about.
logger.Infow("minted", "namespace", ns)
```

## The numbers

A log says what happened once. A metric is a number watched over time. The
second cannot be reconstructed from the first without reading every line, which
is the whole argument for having both.

Metrics ride the same client. There is no second switch: with a DSN they are
emitted, without one every call is a method on a no-op that discards it.

Every number the node emits is named in `internal/measure`, in one const block.
That is the point of the package — the set is one screen, not something found by
grepping for calls. Today it is: attestations taken in over the API and how long
each write took, how long the attestation query ran and how much it answered with, admissions by level,
refusals by which of the three states turned the caller away, and Pulse's queue
depth beside its active workers.

### Writing one worth having

```go
measure.Count(measure.Refused, 1, measure.String(measure.AttrOutcome, why))
measure.Took(measure.QueryTook, time.Since(asked))
measure.Sized(measure.QueryReturned, len(attestations))
measure.Gauge(measure.QueueDepth, float64(queued))
```

**A dimension's values must be few.** Every distinct value is its own series and
costs. A level is four words. A refusal outcome is three. An actor, a DID, a
path or an ID is unbounded — those belong in a log line, where one entry costs
one entry.

**Name the metric, not the moment.** `qntx.attestations.written` is a number
that means the same thing next year. A metric named after the function that
emits it stops meaning anything the day that function moves.

**A pair beats a number.** Depth alone does not say whether a queue is loaded or
stuck; depth beside active workers does. Duration alone does not say whether a
query got slower or bigger; duration beside result count does.

**A dimension goes out as it was written**, the same as a field. A dimension is
a bucket, so a value that is unique per request makes a series nobody can read —
which is the same reason not to put an identity in one.

## Proving it works

Set `min_level = "info"` and `debug = true`, then start the node.

The startup line — `Shipping logs and metrics to Sentry` — is itself the first
entry that ships, and `debug` prints what the SDK did with it. If that line is
in the Sentry project, the path is whole: config, client, core, batch, network.

For the numbers, ask the node for attestations. One `GET /api/attestations`
puts a duration and a result count on the wire, and a request with no session
puts a refusal there.

To see an issue and not only a log line, stop the node's store while it runs.
`WatchOperationalStore` ends the process with the reason as an error field, and
that is the shape the issue path was built for.
