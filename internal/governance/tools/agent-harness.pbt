control {
  name: "agent-harness-harness"
  msg: "The harness it runs in: ${says}."
}

control {
  name: "agent"
  msg: "The Node Agent: QNTX itself as expressed to ROOT, run by the node in a Coding Agent Harness."
}

control {
  name: "agent-say"
  msg: "Says something to the Node Agent in the harness named and gives what it answered. In each harness it is one session that continues, written down by the agent as it goes and read with agent session. A picture attached travels by its file id (ADR-054)."
}

control {
  name: "agent-say-says"
  msg: "What is said to it."
}

control {
  name: "agent-am"
  msg: "Who the Node Agent is and how the node runs it, in the harness named, or in every harness it can be spoken to in."
}

control {
  name: "agent-session"
  msg: "The Node Agent's one session in the harness named, whole: everything said to it there by whoever said it, as a transcript."
}

control {
  name: "agent-stop"
  msg: "Stops the Node Agent's turn running in the harness named, as a person stops it: what it printed until then stays in its session, and it answers no more in that turn. Answers who the Node Agent is now."
}
