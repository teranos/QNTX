control {
  name: "agents-namespace"
  msg: "The namespace whose agent this is."
}

control {
  name: "agents-harness"
  msg: "The harness it runs in: claude, pi or codex. A namespace holds an agent in each."
}

control {
  name: "agents"
  msg: "The namespace agent: a common agent of the namespace it is opted into, shared by everyone who has reach on it, on its own sign-in."
}

control {
  name: "agents-set"
  msg: "Opts the namespace into an agent: the model it is, and how it runs. Set by the namespace's owner, ROOT or SUPER. A different model is a different agent."
}

control {
  name: "agents-set-model"
  msg: "The model it is: Claude's full name in Claude Code, the provider model id in Pi or Codex."
}

control {
  name: "agents-set-effort"
  msg: "In Claude Code, the effort it runs at: medium, high, xhigh or max."
}

control {
  name: "agents-set-permission-mode"
  msg: "In Claude Code, the permission mode it runs in when whoever speaks names none."
}

control {
  name: "agents-set-allow"
  msg: "In Claude Code, the tools it may use without being asked, by Claude Code's own names, comma-separated."
}

control {
  name: "agents-set-sandbox"
  msg: "In Codex, the explicitly selected sandbox."
}

control {
  name: "agents-set-thinking"
  msg: "In Pi, the thinking level it runs at."
}

control {
  name: "agents-set-provider"
  msg: "In Pi, the provider its model calls are made at, on the namespace's key of that name (keys set)."
}

control {
  name: "agents-am"
  msg: "Who the namespace's agent is and how it runs, in the harness named."
}

control {
  name: "agents-say"
  msg: "Says something to the namespace's agent and gives what it answered. One session that continues, shared by everyone who has reach on the namespace, written down in the namespace by the agent as it goes. A picture attached travels by its file id (ADR-054)."
}

control {
  name: "agents-say-says"
  msg: "What is said to it."
}

control {
  name: "agents-session"
  msg: "The namespace agent's one session in the harness named, whole: everything said to it there by whoever said it, as a transcript."
}
