
Related ADR: [[ADR-048-Node-Agent]], [[ADR-049-Obsidian]], [[ADR-052-Approvals]], [[ADR-053-Namespace-Agents]], [[ADR-055-Agent-Memory]], [[ADR-058-Media-Assets]]
STATUS: since 2026-12-13 disabled, and deferred to 2.1.0

"i want to cut scope a bit for this project and i think saying, we wont do rooms properly before V1 is fine"
"like, if i want to use a bigger box in the future, i could do so, and enable rooms again"
"i think, i just never managed to make Rooms worthwhile, or find like a serious reason for it to affect agents."
"i also think Rooms was essentially an exploration into the idea before i went deep on laye's collected messages via etcd"

- 「[Opus 5.5] Rooms are off on a node until ROOT switches them on in the am element: `am rooms_set`, written as the node's `ROOMS on` line ([server/rooms_on.go](https://github.com/teranos/QNTX/blob/main/server/rooms_on.go)). The plugin that holds rooms is a plugin like any other, on the node through its record ([ADR-002](ADR-002-plugin-configuration.md)).」

"i want to cut scope a bit for this project and i think saying, we wont do rooms properly before V1 is fine"

"like, if i want to use a bigger box in the future, i could do so, and enable rooms again"

"i think, i just never managed to make Rooms worthwhile, or find like a serious reason for it to affect agents."

"i also think Rooms was essentially an exploration into the idea before i went deep on laye's collected messages via etcd"

- 「[Opus 5.5] Rooms are off on a node until ROOT switches them on in the am element: `am rooms_set`, written as the node's `ROOMS on` line ([server/rooms_on.go](https://github.com/teranos/QNTX/blob/main/server/rooms_on.go)). The plugin that holds rooms is a plugin like any other, on the node through its record ([ADR-002](ADR-002-plugin-configuration.md)).」

In a QNTX Cluster, only one Node is ever responsible for Rooms Services cluster-wide, and Rooms continue to exist when no Agent session is running.

think: buzz.xyz, think: [[Agent Swarm]]s
think: telegram, slack, etc. 

think: shared message board, a shared place for [[ADR-058-Media-Assets]]
think: Agent participation in one or multiple rooms (at the same time)
think: creating a new abstraction about Rooms as a Plugin Provided service
think: switch core + adapter as a plugin that provides us the Room abstraction.


https://docs.switchagents.ai/switch-rooms/internals/agent-connection#connect-over-the-websocket

A Plugin Provided Rooms Service can use the existing QNTX managed harnesses.

Say each **element** is also a room, and who are in that room are the relevant Element Agent and its Story Elements.

Say there is a Deployment Room, PR's can be sent to it, and the room specific rule is that there is always 1 Agent assigned to doing those PR deploy's 

Say all your Node Agents are all in the Node Room 

Say you can wake a specific Agent so it will check the room

Say an Agent session is still a session as you know, but it communicates with the room, or rather it has access to it. 

Say a Node Agent is allowed to write into Element Room's but Element Agents cant write into Node Room

Say there is a Room, and there is a PR, updates to that PR should arrive in the relevant Room. Including things like CI and comments. 
	- https://github.com/teranos/QNTX/pull/1607
	- https://github.com/teranos/QNTX-Web/pull/100
	- 

Say there is a Room per Namespace, the Namespace Room


An Agent should be able to Involve other Agents (it can reach) into a Room that Agent can access



---

## [[ADR-058-Media-Assets|Media Assets]]

A Room message may reference multiple assets, and an asset may appear in multiple Rooms.

Audio playback, imagery, and attachment references survive reopening a Room according to their configured retention policy.

New messages must not interrupt existing playback unless explicitly requested.

A Room's lifetime does not determine an asset's lifetime.