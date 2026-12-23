control {
  name: "memory-store"
  msg: "The Memory Store, by its name: the name its agent holds (i name), or what the node calls an agent that holds none."
}

control {
  name: "memory-memory"
  msg: "The memory, by its name: the note's, without .md."
}

control {
  name: "memory"
  msg: "The Memory Store the node holds for each agent (ADR-055): a folder of the vault, each memory a note in it."
}

control {
  name: "memory-stores"
  msg: "Every Memory Store the node holds, the vault that backs them and the place in it."
}

control {
  name: "memory-keep"
  msg: "Says where agents' memory is kept: a place in a vault the node keeps a copy of, one folder per Memory Store under it. One vault backs memory; said of another, the first backs it no more. Nothing already written moves."
}

control {
  name: "memory-keep-name"
  msg: "The vault's name, as Obsidian Sync names it."
}

control {
  name: "memory-keep-place"
  msg: "The place in the vault, as a folder's path in it."
}

control {
  name: "memory-list"
  msg: "Every memory of a store, by name, with when each was last written."
}

control {
  name: "memory-read"
  msg: "One memory, whole, as the note reads now."
}

control {
  name: "memory-write"
  msg: "Writes one memory whole, as a note in the store. Written by an agent, it stands inside 「 」 with the agent's name first, and the node sees to that; written by a person, it is as they wrote it."
}

control {
  name: "memory-write-text"
  msg: "What the memory says, whole."
}

control {
  name: "memory-forget"
  msg: "Forgets one memory: its note is removed from the store, and the agent holds it no more."
}

control {
  name: "memory-merge"
  msg: "Merges another store into this one: every memory of it becomes this store's, and the other is gone. Refused, with nothing moved, when both hold a memory by one name."
}

control {
  name: "memory-merge-from"
  msg: "The store that is merged in, by its name."
}
