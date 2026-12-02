# Plugin-Pulse Integration: Plugins Register Async Handlers

A plugin's handlers run as Pulse jobs, with no Go code in core per handler. Decided in [ADR-004](../adr/ADR-004-plugin-pulse-integration.md).

## How it works

- A plugin announces the handler names it can execute in its `InitializeResponse`.
- For each name, the node registers a proxy handler with Pulse once the plugins have loaded. A job with that `handler_name` is forwarded to the plugin over the `ExecuteJob` RPC, and the plugin answers with success, error and progress.
- Pulse owns the job's state and its timeout; the plugin only executes.
- The Python plugin also announces handlers saved as attestations (`qntx handler create <name>`), as `python.<name>`.

```
Job handler_name="python.script"
  → Pulse worker
  → proxy handler
  → ExecuteJob RPC
  → plugin
```

## Open

- `ixgest.git` is still a handler in core; it is to move into the code plugin, leaving the ATS parser generic.
