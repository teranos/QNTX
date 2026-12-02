# Pulse

The pulsing heartbeat of QNTX - what makes intelligence continuous.

## Why Pulse?

Intelligence isn't one-off queries. Real systems need **continuous background work**: ingesting data, processing updates, enriching entities, running scheduled analysis.

Without centralized control, this never ends. You add another cron job, another scheduler, another ad-hoc background task - until you have chaos.

**Pulse is the answer**: A single place to reason about continuous compute, system resources, and priorities. It ensures you stay within API limits and schedule work intelligently.

## Parts

- **Schedules** (`pulse/schedule`): the ticker enqueues a job each time a schedule is due.
- **Queue and workers** (`pulse/async`): workers take queued jobs and run each through the handler registered under its name.
- **Rate limiter** (`pulse/ratelimit`): a sliding window of calls per minute; a job over it is paused, not failed.

A handler is a name (`domain.operation`, or `<plugin>/<handler>` for a plugin) and an `Execute(ctx, job)`. The job's payload belongs to the handler's domain; Pulse does not read it.

```toml
「[Opus 5.5] [pulse]」
「[Opus 5.5] workers = 1」
ticker_interval_seconds = 1
```

The HTTP API is in [openapi.json](https://github.com/teranos/QNTX/blob/main/server/openapi/openapi.json).

## 「[Opus 5[1m]] Plugins」

A plugin's handlers run as Pulse jobs, with no Go code in core per handler ([ADR-004](../docs/adr/ADR-004-plugin-pulse-integration.md)). A plugin announces the handler names it can execute when it initializes; the node registers a proxy for each once the plugins have loaded, and a job with that name is forwarded to the plugin over the `ExecuteJob` RPC. Pulse owns the job's state and timeout; the plugin only executes.

## Executions

Every run of a scheduled job is an execution: its status, when it started and ended, its logs, a result summary and its error. The job detail panel lists them.

```http
GET /api/pulse/jobs/{job_id}/executions
GET /api/pulse/executions/{execution_id}
GET /api/pulse/executions/{execution_id}/logs
```

Starts, completions and failures are broadcast over WebSocket as `pulse_execution_started`, `pulse_execution_completed` and `pulse_execution_failed`.

## Semantic operations

ATS actions (⟶) run asynchronously as Pulse jobs. The actions and their configuration are described in [ats/so](../ats/so/README.md).

## 「[Opus 5.5] Open」

- A job naming a handler that is not registered is accepted, and fails only when a worker takes it ([#832](https://github.com/teranos/QNTX/issues/832)).
- Executions are never deleted ([#549](https://github.com/teranos/QNTX/issues/549)).
- Priority levels and rich schedule expressions ([#809](https://github.com/teranos/QNTX/issues/809)).

## Related

- [ADR-036-GRACE.md](../docs/adr/ADR-036-GRACE.md): graceful startup and shutdown
- [two-phase-jobs.md](../docs/architecture/two-phase-jobs.md): jobs with phases and children
- [pulse-resource-coordination.md](../docs/architecture/pulse-resource-coordination.md): system resource management (proposal)
