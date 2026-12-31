# ADR-026: Namespaces

Date: 2026-08-05
Status: Half-implemented. See Not done.

## Decision

### A namespace is named

A namespace is a name. An identity inside QNTX owns it. A DID outside QNTX
proves you have access to that identity.

"Creating a namespace, makes that user the owner of one."

"A namespace is defined and configured by it's `ns.toml`"

"A namespace is created disabled and can be enabled by one of it's owners."

### 「[Opus 5.5] The default is named after its node」

「[Opus 5.5] q's am.toml already declares l serving `default`. A primary refuses a second peer serving it ("a namespace lives at one"), so q would not start with T serving `default` too.」

"ah, interesting, are you saying namespace name needs to be unique clusterwide/"

「[Opus 5.5] Unique among one primary's peers, compared by slug. A node's own namespaces are its own; the clash is only in what the primary is told each peer serves.」

"but l will keep serving it, but also, i am actually considering something slightly more radical now."

"we accept that namespaces are said to be uniquiquely named within the same cluster"

"but we forego the default namespace default name being default"

"instead it would be default-{node_name} ffrom now on."

"and during a new node, you set the name only once,"

「[Opus 5.5] Do the nodes that already exist rename their `default`, or keep it while only new nodes get the new name?」

"so the default namespace get's its name once and doesnt change"

「[Opus 5.5] Does `system` stay `system` on every node?」

"system is never served"

- 「[Opus 5.5] A node made from now on names its default `default-<the slug of its name>`: T's is `default-t`.」
- 「[Opus 5.5] A node made before keeps the name its default was given, `default`.」
- 「[Opus 5.5] The node keeps that name beside its key ([ADR-061](ADR-061-A-Node-States-Its-Own-Name.md)), says it once at start, and every store opens under it.」
- 「[Opus 5.5] A primary refuses two peers serving one namespace (`nodes.peers`). `system` is never served, so it is never among them.」

### Reach is granted

A User can reach a namespace through REACH granted and struck by ROOT, [[ADR-031-Users]] 

Disabling a namespace refuses reads by all non-owners and writes for everyone. 
### Namespaces are their own universes

Namespaces don't mix and mesh. They are their own universes.

A USER does not see what namespace or project something belongs to. 
A watcher in namespace A does not fire on an attestation in namespace B. 
They are not the same world.

#### Nothing crosses

A canvas lives in one namespace and only that one.

The `system` namespace is the node: `node_identity`, the row keyed `'self'`.

"system namespace should have no canvas"

"For non-default namespaces the canvas needs to be explicitly created and named."

"watcher should be per namespace"
"schedules should be per namespace"

"not all namespaces need watchers enabled."
"not all namespaces need schedules enabled."

"not all namespaces need to have access to all plugins"
"not all plugins need to have access to all namespaces"

### 「[Fable 5.2] A namespace remembers by meaning」

"Yo, but dont you think we should see it as a QNTX namespace  ?"
"a namespace remembers by meaning, in Qdrant."

- 「[Fable 5.2] An attestation is embedded in the namespace it was made in, and nowhere else.」
- 「[Fable 5.2] The embeddings of a namespace are rows in its own file, and vectors in an index of the vector search provider ([[ADR-016-vector-search-as-plugin-provided-service|ADR-016]]) that is named for the namespace and the model.」
- 「[Fable 5.2] A search by meaning answers from the namespace it is asked in.」
- 「[Fable 5.2] Qdrant is the provider: one collection for each index, so one for each namespace and model.」

### Namespaces are flat

DIDs don't nest.

### `by` is the signer

`by` is the signer. 

### Foreign attribution goes to attributes

Attribution on an ingested claim becomes provenance in attributes.

## Not done


Schedules are one table for the node. A schedule created during a sigil call
keeps its creator's namespace, and each run carries it to the plugin. Every
other schedule has none.

- 「[Fable 5.2] The default's embeddings are still rows in the operational db; every other namespace's are in its own file.」
- 「[Fable 5.2] Clusters, projections and the counts of what is embedded are still the default's alone.」

- Attestations and observers are per namespace.

- Reach is a granted relation (ADR-031). What grants and strikes it is unbuilt;
- disabling a namespace refuses reads, and a login stands.
