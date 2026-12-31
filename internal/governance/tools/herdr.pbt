control {
  name: "herdr"
  msg: "The agents that run in herdr-core: on this node, and on every node it knows, each as that node says of itself behind its own gate. Nothing here reaches another machine's core, and nothing here carries a word to an agent."
}

control {
  name: "herdr-here"
  msg: "Lists the agents that run in this node's herdr cores: root's, which holds the Node Agent, and the agents' core, which holds every other agent. Each agent with whose it is, its session, and what herdr-core says it is doing: idle, working, done, blocked or error. A core the node keeps that is not heard is said, with why."
}

control {
  name: "herdr-everywhere"
  msg: "Lists the agents that run in herdr-core on this node and on each of its peers: each peer is asked what it says of itself, as you, over NATS where it can, and its own gate decides what you see. A peer that is not heard is said, with why, and never shown as a node with no agents."
}

control {
  name: "herdr-node"
  msg: "The node, as this node names it."
}

control {
  name: "herdr-heard"
  msg: "Whether the node answered."
}

control {
  name: "herdr-unheard"
  msg: "Why the node, or a core of it, was not heard, as it was said."
}

control {
  name: "herdr-cores"
  msg: "Each core the node keeps, root or agents, and whether it was heard."
}

control {
  name: "herdr-agents"
  msg: "Each agent's session in a core that was heard: who, namespace or element and model as its home says, core, terminal, session, state (live or finished), status (idle, working, done, blocked or error), what it waits on a person for while blocked, and since when."
}

control {
  name: "herdr-everywhere-nodes"
  msg: "This node first, then each of its peers, each as herdr here answers it. Of a peer, changed is when this node last heard it say on NATS that its agents changed, which it says as they change, with nothing of what: empty when it was not heard to since this node started."
}
