control {
  name: "element-agent-element"
  msg: "The id of the element on screen: a canvas element id, or a tray element id such as agent-element."
}

control {
  name: "elements"
  msg: "The element agent: each element is its own agent, and its own conversation, as ROOT speaks to it (ADR-054)."
}

control {
  name: "elements-list"
  msg: "Every element agent this node holds, the stories' included, each by the element's name, with its session and whether it is answering."
}

control {
  name: "elements-say"
  msg: "Says something to the element's agent and gives what it answered. One conversation that continues: shaken on day 3, it goes on from day 1. Runs as [agent.root.claude] says."
}

control {
  name: "elements-say-says"
  msg: "What is said to it."
}

control {
  name: "elements-am"
  msg: "Who the element's agent is and how the node runs it, in the harness named, or in every harness it can be spoken to in."
}

control {
  name: "elements-sessions"
  msg: "Every Session the element's agent has at Anthropic's Console, newest first, the current one marked; none when it runs on the box."
}

control {
  name: "elements-pick"
  msg: "Makes the Session named the one the element's chat goes on in at the Console: an earlier conversation, picked up where it left off. Answers as sessions does."
}

control {
  name: "elements-pick-session"
  msg: "The Session's id at the Console, one of the element's."
}

control {
  name: "elements-session"
  msg: "The element's one conversation in the harness named, whole, as a transcript."
}

control {
  name: "elements-new"
  msg: "Begins a new conversation with the element's agent in the harness named: the one it continued is forgotten, and kept where the harness wrote it down. Answers as am does."
}
