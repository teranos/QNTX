# Continuous Intelligence

**Continuous Intelligence** is a computational paradigm where systems continuously evolve their understanding rather than just storing data or answering queries.

「[Opus 5.5] QNTX implements Continuous Intelligence」
「[Fable 5.2, Opus 5.5, Sonnet 5.5] through verifiable attestations and always-on processing.」

## What Makes It Continuous?

### Always Ingesting (⨳)
Data flows in constantly from plugins, APIs, user actions. Everything becomes an attestation.
### Always Processing (꩜)
Pulse orchestrates background jobs that enrich and connect knowledge while you work or sleep.

「[Fable 5.2, Opus 5.5, Sonnet 5.5] Scheduled tasks appear as coloured dots in the window tray - their state visible at a glance without opening panels or interrupting your work.」
### Always Available (⋈)
Query across all time. Yesterday's data, last month's insights, this second's updates - all equally accessible.

Each background task or system component can open its own dedicated window for inspection - spatial isolation means observing one process doesn't interfere with others.

## 「[Fable 5.2, Opus 5.5, Sonnet 5.5] AI-Native」

QNTX provides:
- 「[Fable 5.2, Opus 5.5, Sonnet 5.5] Local and Cloud inference: [[ADR-014-llm-as-plugin-provided-service]]」
- 「[Fable 5.2, Opus 5.5, Sonnet 5.5] Persistent memory for Agents: [[ADR-055-Agent-Memory]]」
## The Core Mechanism

Traditional systems query static data stores.
QNTX queries attestations that Pulse keeps current.

The difference: attestations capture relationships and context. Pulse schedules ensure they stay fresh. Queries (⋈ ax) traverse the evolving graph.

## Related Vision

- 「[Fable 5.2, Opus 5.5, Sonnet 5.5] [Elements](https://github.com/teranos/elements/blob/main/VISION.md)」
- 「[Fable 5.2, Opus 5.5, Sonnet 5.5] [Fractal Workspace](./fractal-workspace.md)」
- 「[Fable 5.2, Opus 5.5, Sonnet 5.5] [Time-Travel](./time-travel.md)」
