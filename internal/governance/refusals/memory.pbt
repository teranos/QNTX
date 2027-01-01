control {
  name: "no-vault-backs-memory-on-this-node"
  msg: "no vault backs memory on this node: it keeps none, and memory is kept in the vault of the node that keeps one, at the place memory keep says"
}

control {
  name: "a-memory-store-is-named-as-one"
  msg: "a Memory Store is named as one folder is, and this said ${name}"
}

control {
  name: "a-memory-is-named-as-one-note"
  msg: "a memory is named as one note is, and this said ${name}"
}

control {
  name: "where-memory-is-kept-was-not-read"
  msg: "where memory is kept, ${kept}, was not read: ${error}"
}

control {
  name: "where-memory-is-kept-is-a-place"
  msg: "where memory is kept is a place inside the vault, and this said ${place}"
}

control {
  name: "vault-list-answered-something-that-is-no"
  msg: "vault list answered something that is no vaults"
}

control {
  name: "the-node-keeps-no-vault-named"
  msg: "the node keeps no vault named ${name}"
}

control {
  name: "this-node-serves-no-vault-list-so"
  msg: "this node serves no vault list, so no vault backs memory"
}

control {
  name: "holds-no-memory-named"
  msg: "${store} holds no memory named ${name}"
}

control {
  name: "the-memory-of-was-not-read"
  msg: "the memory ${name} of ${store} was not read: ${error}"
}

control {
  name: "a-memory-is-written-by-whoever-the"
  msg: "a memory is written by whoever the node admitted, and this asking came through no gate"
}

control {
  name: "the-name-of-the-agent-writing-was"
  msg: "the name of the agent writing was not read: ${error}"
}

control {
  name: "a-memory-says-something-and-this-said"
  msg: "a memory says something, and this said nothing: memory forget removes one"
}

control {
  name: "the-memory-store-was-not-made"
  msg: "the Memory Store ${store} was not made: ${error}"
}

control {
  name: "the-memory-of-was-not-written"
  msg: "the memory ${name} of ${store} was not written: ${error}"
}

control {
  name: "the-memory-of-was-not-forgotten"
  msg: "the memory ${name} of ${store} was not forgotten: ${error}"
}

control {
  name: "is-merged-into-another-store-not-into"
  msg: "${store} is merged into another store, not into itself"
}

control {
  name: "holds-no-memory-to-merge"
  msg: "${other} holds no memory to merge"
}

control {
  name: "and-both-hold-nothing-was-merged"
  msg: "${store} and ${other} both hold ${both}: nothing was merged"
}

control {
  name: "the-memory-of-was-not-merged-into"
  msg: "the memory ${memory} of ${other} was not merged into ${store}: ${error}"
}

control {
  name: "no-node-keeps-memory"
  msg: "no node says it keeps memory: the one that keeps a vault says so on its card, and of the peers of this node ${said}"
}

control {
  name: "memory-is-kept-by-more-than-one"
  msg: "${nodes} each say they keep memory, and one node keeps it: none is picked"
}

control {
  name: "a-node-did-not-answer-about-memory"
  msg: "${peer} was asked about memory and did not answer: ${error}"
}

control {
  name: "the-node-that-keeps-memory-says-it-does-not"
  msg: "the card of ${peer} says it keeps memory, and asked for it, it says: ${says}"
}

control {
  name: "a-node-answered-what-is-no-memory"
  msg: "${peer} was asked about memory, and what it answered did not read: ${error}"
}

control {
  name: "no-node-keeps-the-vault-named"
  msg: "no node keeps a vault named ${name}: ${said}"
}

control {
  name: "memory-is-kept-in-one-of-its-vaults"
  msg: "this node keeps ${vaults}, and memory is kept in one: memory keep says which, and the place in it"
}
