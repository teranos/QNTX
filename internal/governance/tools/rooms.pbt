control {
  name: "rooms-provider"
  msg: "The plugin that holds the room, by its name. Not sent, the one plugin that holds rooms."
}

control {
  name: "rooms-room"
  msg: "The room, as its provider names it."
}

control {
  name: "rooms-thread"
  msg: "The thread inside the room to answer in. Empty is the room itself."
}

control {
  name: "rooms"
  msg: "The rooms the node's plugins hold (ADR-057): what is said in each, and who is woken there."
}

control {
  name: "rooms-list"
  msg: "Every room a plugin holds."
}

control {
  name: "rooms-get"
  msg: "One room: what it is, what it is connected to, and the agents in it."
}

control {
  name: "rooms-read"
  msg: "What was said in a room, oldest first."
}

control {
  name: "rooms-read-limit"
  msg: "The most to answer."
}

control {
  name: "rooms-read-since"
  msg: "Only what was said at or after this, RFC3339."
}

control {
  name: "rooms-read-before"
  msg: "Only what was said before this, RFC3339."
}

control {
  name: "rooms-post"
  msg: "Says something in a room, as whoever asks: an agent by its token, a person as no agent."
}

control {
  name: "rooms-post-body"
  msg: "What is said."
}

control {
  name: "rooms-wake"
  msg: "Wakes agents in a room with what is said to them, and answers whether each wake arrives. A woken Node Agent runs a turn on the node, and its answer is posted into the room as it."
}

control {
  name: "rooms-wake-agents"
  msg: "The agents to wake, by the names the room holds them under, comma-separated."
}

control {
  name: "rooms-wake-says"
  msg: "What they are woken with."
}
