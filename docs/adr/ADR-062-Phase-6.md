# 「[Opus 5.5] ADR-062: Phase 6」

「[Opus 5.5] Date: 2026-12-17」
「[Opus 5.5] Status: Proposed」

## 「[Opus 5.5] North Star」

「[Opus 5.5] From laye ([QUOTES](https://github.com/Ground-Institute/laye/blob/main/QUOTES.md) P2P2A2A_Q_001, [README](https://github.com/Ground-Institute/laye/blob/main/README.md)):」

"the idea is that we can run laye, and the agent harness sessions will still retain their connectivity between different locations."

"i want laye to also be the A2A layer, collections get placed into and be added or removed from and be released."

"hm... i guess QNTX hosts them, but isn't exclusive host, herder-core would be another one."

「[Opus 5.5] Lamplighter, q's Node Agent, proposed herdr phases 0 to 6 on 2026-12-07.」

"Phases 6 is really like the North Star here"

"But agents reach each other already, using laye, and I want to stay in control of all communications"

- 「[Opus 5.5] hc runs agents and shows them; what is said to an agent goes through laye (`herdr.Quiet`).」
- 「[Opus 5.5] Phases 1 to 5 are merged: #1970, #1976, #1977, #2023, #2065, #2072, #2077, #2078, #2080, #2098.」

## 「[Opus 5.5] Whose herdr-core」

"fork it, we will be maintaining our own"

"its QNTX owned"

"not Mycelia"

- 「[Opus 5.5] teranos/herdr-core is ours. QNTX pins what it runs ([ADR-059](ADR-059-Harness-is-a-Plugin.md)); a pin says where its archives are, herdr's releases or ours.」

## 「[Opus 5.5] Versions」

"but make it so we can support multiple versions of it though and that we can roll back easily"

"i need to not get locked out ever"

"and for us the be able to chaneg the version while QNTX is still running"

"no, switching version isnt that"

"switch onlt for new sessions"

"old ones unaffectd"

- 「[Opus 5.5] QNTX pins every herdr-core it may run. One of them is the one a new session starts in.」
- 「[Opus 5.5] Each version runs as a core of its own: herdr-core's sessions (`HC_SESSION`) keep cores apart on one machine, each with its own socket and terminals.」
- 「[Opus 5.5] A session stays in the core it started in until it ends. Choosing another version moves no session.」
- 「[Opus 5.5] The version for new sessions is chosen while the node runs (`herdr use`); choosing the one before is the roll back.」
- 「[Opus 5.5] The node keeps the choice, and a node started again starts new sessions in the version chosen.」
- 「[Opus 5.5] The node stops no core. The core of every pinned version is held, since hc cannot ask a core whether it runs without starting it.」
- 「[Opus 5.5] A version whose core does not start, or does not answer, is not chosen; the one before it stays chosen.」

"its like Phase 6"

## 「[Opus 5.5] What herdr-core already does」

- 「[Opus 5.5] A core restarted keeps its terminals: on l, 2026-12-17, the same pids before and after `hc server restart`. k's unit `qntx-herdr-core` is `KillMode=process`.」
- 「[Opus 5.5] `hc machine update box` copies this hc there and restarts that core, and its terminals keep running ([machines](https://github.com/teranos/herdr-core/blob/teranos/docs/machines.md)). `hc machine add --session` reaches a core of another session on the same host.」

"So, Phase 6"

## Related

- [ADR-059](ADR-059-Harness-is-a-Plugin.md)
- [ADR-048](ADR-048-Node-Agent.md)
