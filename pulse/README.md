# Pulse

The pulsing heartbeat of QNTX - what makes intelligence continuous.

## Why Pulse?

Intelligence isn't one-off queries. Real systems need **continuous background work**: ingesting data, processing updates, enriching entities, running scheduled analysis.

Without centralized control, this never ends. You add another cron job, another scheduler, another ad-hoc background task - until you have chaos.

**Pulse is the answer**: A single place to reason about continuous compute, system resources, and priorities. It ensures you stay within API limits and schedule work intelligently.

## 「[Fable 5.2, Opus 5.5, Sonnet 5.5] Parts」

- 「[Fable 5.2, Opus 5.5, Sonnet 5.5] **Schedules** (`pulse/schedule`): the ticker enqueues a job each time a schedule is due.」
- 「[Fable 5.2, Opus 5.5, Sonnet 5.5] **Queue and workers** (`pulse/async`): workers take queued jobs and run each through the handler registered under its name.」
- 「[Fable 5.2, Opus 5.5, Sonnet 5.5] **Rate limiter** (`pulse/ratelimit`): a sliding window of calls per minute; a job over it is paused, not failed.」

「[Fable 5.2, Opus 5.5, Sonnet 5.5] A handler is a name (`domain.operation`, or `<plugin>/<handler>` for a plugin) and an `Execute(ctx, job)`. The job's payload belongs to the handler's domain; Pulse does not read it.」

```toml
「[Opus 5.5] [pulse]」
「[agent] workers = 1」
「[Fable 5.2, Opus 5.5, Sonnet 5.5] ticker_interval_seconds = 1」
```

「[Fable 5.2, Opus 5.5, Sonnet 5.5] The HTTP API is in [openapi.json](https://github.com/teranos/QNTX/blob/main/server/openapi/openapi.json).」

## 「[Opus 5.5] Plugins」

「[Fable 5.2, Opus 5.5, Sonnet 5.5] A plugin's handlers run as Pulse jobs, with no Go code in core per handler ([ADR-004](../docs/adr/ADR-004-plugin-pulse-integration.md)). A plugin announces the handler names it can execute when it initializes; the node registers a proxy for each once the plugins have loaded, and a job with that name is forwarded to the plugin over the `ExecuteJob` RPC. Pulse owns the job's state and timeout; the plugin only executes.」

## 「[Fable 5.2, Opus 5.5, Sonnet 5.5] Executions」

「[Fable 5.2, Opus 5.5, Sonnet 5.5] Every run of a scheduled job is an execution: its status, when it started and ended, its logs, a result summary and its error. The job detail panel lists them.」

```http
「[Fable 5.2, Opus 5.5, Sonnet 5.5] GET /api/pulse/jobs/{job_id}/executions」
「[Fable 5.2, Opus 5.5, Sonnet 5.5] GET /api/pulse/executions/{execution_id}」
「[Fable 5.2, Opus 5.5, Sonnet 5.5] GET /api/pulse/executions/{execution_id}/logs」
```

「[Opus 5.5] Finished jobs and executions are kept for 7 days.」

「[Fable 5.2, Opus 5.5, Sonnet 5.5] Starts, completions and failures are broadcast over WebSocket as `pulse_execution_started`, `pulse_execution_completed` and `pulse_execution_failed`.」

## Semantic operations

ATS actions (⟶) run asynchronously as Pulse jobs. The actions and their configuration are described in [ats/so](../ats/so/README.md).

## 「[Opus 5.5] Open」

- 「[Fable 5.2, Opus 5.5, Sonnet 5.5] A job naming a handler that is not registered is accepted, and fails only when a worker takes it ([#832](https://github.com/teranos/QNTX/issues/832)).」
- 「[Fable 5.2, Opus 5.5, Sonnet 5.5] Priority levels and rich schedule expressions ([#809](https://github.com/teranos/QNTX/issues/809)).」

## 「[Fable 5.2, Opus 5.5, Sonnet 5.5] Related」

- 「[Fable 5.2, Opus 5.5, Sonnet 5.5] [ADR-036-GRACE.md](../docs/adr/ADR-036-GRACE.md): graceful startup and shutdown」
- 「[Fable 5.2, Opus 5.5, Sonnet 5.5] [two-phase-jobs.md](../docs/architecture/two-phase-jobs.md): jobs with phases and children」
- 「[Fable 5.2, Opus 5.5, Sonnet 5.5] [pulse-resource-coordination.md](../docs/architecture/pulse-resource-coordination.md): system resource management (proposal)」
