# ADR-061: A node states its own name

Date: 2026-12-07
Status: Decided

"where do we get valid identifiers for node from?"

"can we honestly say that we can address q or l or k directly like it ?"

## Where a node says it

"The Node should state their own name right?"

「[Opus 5.5] I recommend the agent card over did.json.」

"yes"

- 「[Opus 5.5] On the agent card the node signs with its key: `name` is `[node] name`, and the node extension's `origin` is what a request signed for it names ([ADR-039](ADR-039-Sigils.md)). `/.well-known/did.json` holds the key alone.」

"so, in a sense, both laye and qntx need to have this, essentially"

- 「[Opus 5.5] laye's card says `laye`, the origin it was reached at, and `in_front_of`: the node's key, with the name and origin the node's own card says.」

## A node has a name

"let's say it becomes required to have a name, nameless cannot exist anymore once all nodes have a name"

- 「[Opus 5.5] A QNTX whose am.toml says no `node.name`, or an empty one, does not start.」

"i say no two Nodes may hold the same name"

- 「[Opus 5.5] A name is read only from a card whose signature is the key the card names. One name said by two keys is held by neither: a primary refuses `/n/<label>` for each peer saying it, and a peer saying the primary's own name.」

## What a caller signs for

"i mean like, what the node names itself right?"

- 「[Opus 5.5] A request is signed for the origin the receiver's card says, never one a caller was told. Where a caller reaches a node (`nodes.direct`, a peer's `origin` and `return_address`) stays the caller's.」

## What a caller calls it

"A node's name is carried with it"

"A node's name is tied to it's identity"

- 「[Opus 5.5] A primary calls a peer what its card says, and logs a peer `nodes.peers` calls otherwise. A pbt's `qntx` block names no node: `ground node` reads the name from the card at its `url`.」

## Proven

- 「[Opus 5.5] 2026-12-07, knowing only where k is: signed for the origin k's card says, k answered 200; signed for the address k was reached at, 401.」
