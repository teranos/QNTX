# Pulse Execution History

> **Related**: [`pulse-async-ix.md`](../architecture/pulse-async-ix.md) - Core Pulse architecture

Every run of a scheduled job is an execution: its status (running, completed, failed), when it started and ended, how long it took, its logs, a result summary and its error. They are kept in `pulse_executions`, and the job detail panel lists them with an expandable log viewer.

## API

```http
GET /api/pulse/jobs/{job_id}/executions?limit=50&offset=0&status=completed
GET /api/pulse/executions/{execution_id}
GET /api/pulse/executions/{execution_id}/logs
```

Types: [schedule.proto](https://github.com/teranos/QNTX/blob/main/plugin/grpc/protocol/schedule.proto).

Starts, completions and failures are broadcast over WebSocket as `pulse_execution_started`, `pulse_execution_completed` and `pulse_execution_failed`.

## Open

- Retention: executions are never deleted ([#549](https://github.com/teranos/QNTX/issues/549)).
- Statistics: success rate, durations, trends ([#550](https://github.com/teranos/QNTX/issues/550)).

## Related

- [`task-logging.md`](task-logging.md): how logs are captured
