# Pulse & Async IX: Asynchronous Job Processing

**Pulse** is QNTX's asynchronous job system: long-running work runs in the background, within API rate limits.
For the HTTP API that controls Pulse, see the [Pulse API Documentation](https://github.com/teranos/QNTX/blob/main/server/openapi/openapi.json).

## Parts

- **Schedules** (`pulse/schedule`): the ticker enqueues a job each time a schedule is due.
- **Queue and workers** (`pulse/async`): workers take queued jobs and run each through the handler registered under its name.
- **Rate limiter** (`pulse/ratelimit`): a sliding window of calls per minute; a job over it is paused, not failed.

A handler is a name (`domain.operation`, or `<plugin>/<handler>` for a plugin) and an `Execute(ctx, job)`. The job's payload belongs to the handler's domain; Pulse does not read it.

## Configuration

```toml
[pulse]
workers = 1
ticker_interval_seconds = 1
```

## Open

- A job naming a handler that is not registered is accepted, and fails only when a worker takes it ([#832](https://github.com/teranos/QNTX/issues/832)).
- Priority levels and rich schedule expressions ([#809](https://github.com/teranos/QNTX/issues/809)).

## Related

- [ADR-036-GRACE.md](../adr/ADR-036-GRACE.md): graceful startup and shutdown
- [config-system.md](config-system.md): Pulse settings
- [pulse-resource-coordination.md](pulse-resource-coordination.md): system resource management
