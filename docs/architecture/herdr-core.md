
- https://github.com/herdrdev/herdr-core

[[herdr]]
[[libghostty-vt]]
## North Star

"Phases 6 is really like the North Star here"

- 「[Opus 5.5] Said to Lamplighter, q's Node Agent, 2026-12-07 13:11Z (session 4553bc09 on q), in answer to its phased plan of 13:09Z. Its Phase 6, hc machines: one hc view over q, l and k with `machine add --via ssh`, the node as the gate in front, only after phases 1 to 5 hold.」
- 「[Opus 5.5] Phases 0 to 5 of that plan are the ones merged below.」

## Phases, as merged

- 1 #1970, 2 #1976 #1977: the agents' core runs as qntx-hc, agents as qntx-agents (12-10)
- #2023: the node reaches herdr-core through hc, and names no path of its (12-13)
- 3 #2065: every agent but the Node Agent lives and runs in the agents' core (12-13)
- 4 #2072 #2077 #2080: the node follows each core on one feed of its events (12-13, 12-14)
- 5 #2078: an agent's session outlives the node's restart where its doors did not move (12-14)
- 「[Opus 5.5] Open in the same layer: #2098, a session whose turn ended is still live (`internal/herdr/feed.go`).」
- 「[Opus 5.5] Most of it was built by Lamplighter on q, inside the core it was changing. Its transcript on q is 150 MB, last written 2026-12-17 15:44. K's ground namespace holds no row of it.」

## 「[Fable 5.2] What stands」

- 「[Opus 5.5] QNTX pins one herdr-core, 0.1.23, by the sha256 of each upstream archive: `server/parity/herdrcore_0.1.23_d214843/`. A second pin is refused: a build runs one.」
- 「[Opus 5.5] The node unpacks it into `~/.qntx/herdr-core/<version>/` and points `current` at it (`internal/herdr/herdr.go`). Two cores run: the node's, unit `qntx-herdr-core`, and the agents', `qntx-hc-herdr-core`.」
- 「[Opus 5.5] The node keeps a core that already listens (`internal/herdr/keep.go`): a new pin reaches a core only when it restarts. On K the unit is `KillMode=process`; a core restart keeps its terminals (tested on L 2026-12-17, same pids).」

## Our own herdr-core

"fork it, we will be maintaining our own"

- 「[Opus 5.5] teranos/herdr-core, tag v0.1.23-teranos.1: 0.1.23 with herdrdev/herdr-core#681 fixed (through tmux, clicks landed top-left when a program asked for pixel mouse positions, 1016).」
- 「[Opus 5.5] QNTX branch `herdr-core-from-the-fork`: a pin says where its archives are.」

"its QNTX owned"
"not Mycelia"

## Phase 6

"but make it so we can support multiple versions of it though and that we can roll back easily"
"i need to not get locked out ever"
"and for us the be able to chaneg the version while QNTX is still running"
"switch onlt for new sessions"
"old ones unaffectd"
"its like Phase 6"

- 「[Opus 5.5] v0.1.23-teranos.1 is the first version carried beside 0.1.23.」

## Where it went wrong

- [[2026-12-06 Incident — q down]], [q-down](https://github.com/sbvh-nl/q.sbvh.nl/blob/master/q-down.md), [[2026-12-14 Incident — q down]]: the agents' sessions in `qntx-herdr-core` held q's CPU and memory.
- [[Mycelia owns what runs]] section h says Mycelia deploys herdr-core on every machine; this note says QNTX owns it.

