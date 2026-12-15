# 「[Opus 5.5] ADR-061: A node states its own name」

「[Opus 5.5] Date: 2026-12-07」
「[Opus 5[1m]] Status: Decided」

"where do we get valid identifiers for node from?"

## 「[Fable 5.2] Where a node says it」

"The Node should state their own name right?"

「[Fable 5.2] I recommend the agent card over did.json.」

"yes"

- 「[Opus 5.5] On the agent card the node signs with its key: `name` is `[node] name`, and the node extension's `origin` is what a request signed for it names ([ADR-039](ADR-039-Sigils.md)). `/.well-known/did.json` holds the key alone.」

"so, in a sense, both laye and qntx need to have this, essentially"

- 「[Opus 5.5] laye's card says `laye`, the origin it was reached at, and `in_front_of`: the node's key, with the name and origin the node's own card says.」

## 「[Fable 5.2] A node has a name」

"let's say it becomes required to have a name, nameless cannot exist anymore once all nodes have a name"

- 「[Opus 5.5] A QNTX whose am.toml says no `node.name`, or an empty one, does not start.」

"instead it would be default-{node_name} ffrom now on."

"and during a new node, you set the name only once,"

- 「[Opus 5.5] A node keeps the name it was made with, beside its key. A node made before names were kept takes the one am.toml says at its next start. A node whose am.toml names it otherwise does not start.」
- 「[Opus 5.5] Its default namespace is named after it ([ADR-026](ADR-026-Namespaces.md)).」

"i say no two Nodes may hold the same name"

- 「[Opus 5.5] A name is read only from a card whose signature is the key the card names. One name said by two keys is held by neither: a primary refuses `/n/<label>` for each peer saying it, and a peer saying the primary's own name.」

## 「[Fable 5.2] What a caller signs for」

"i mean like, what the node names itself right?"

- 「[Opus 5.5] A request is signed for the origin the receiver's card says, never one a caller was told. Where a caller reaches a node (`nodes.direct`, a peer's `origin` and `return_address`) stays the caller's.」

## 「[Opus 5.5] What a caller calls it」

"A node's name is carried with it"

"A node's name is tied to it's identity"

- 「[Fable 5.2] A caller calls a node what the node's card says, and names no node by hand: a primary calls a peer by its card, and says so when `nodes.peers` calls it otherwise.」
