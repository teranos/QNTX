control {
  name: "claude-code-is-still-being-fetched"
  msg: "Claude Code is still being fetched"
}

control {
  name: "the-node-agent-am-toml-names-did"
  msg: "the Node Agent am.toml names did not start: ${error}"
}

control {
  name: "this-nodes-am-toml-names-no-node"
  msg: "this node's am.toml names no Node Agent ([agent.root]), so there is none to speak to"
}

control {
  name: "this-nodes-am-toml-names-no-claude"
  msg: "this node's am.toml names no Claude Code for the Node Agent ([agent.root.claude]), so it does not run in Claude Code"
}

control {
  name: "no-permission-mode-was-named-and-none"
  msg: "no permission mode was named, and none is set for ${called} (am.toml gives it under [agent.root.claude])"
}

control {
  name: "this-node-has-no-claude-code-to"
  msg: "this node has no Claude Code to run: ${error}"
}

control {
  name: "is-said-nothing-until-it-runs-under-2"
  msg: "${called} is said nothing until it runs under ground (ADR-050): ${error}: ${error2}"
}

control {
  name: "is-said-nothing-until-it-runs-under-3"
  msg: "${called} is said nothing until it runs under ground (ADR-050), and its ground build ended without it: ${error}"
}

control {
  name: "s-work-was-not-trusted-for-the"
  msg: "${called}'s work was not trusted for the rituals it starts: ${error}"
}

control {
  name: "the-claude-plan-token-am-toml-names"
  msg: "the Claude plan token am.toml names did not resolve: ${error}"
}

control {
  name: "claude-code-did-not-say-whether-the"
  msg: "Claude Code did not say whether the agent is signed in: ${error}"
}

control {
  name: "has-no-claude-credential-no-plan-token"
  msg: "${called} has no Claude credential: no plan token is named for it, and it is not signed in; sign it in with claude login"
}

control {
  name: "no-to-read-the-session-of-from"
  msg: "no ${namespace} to read the session of ${called} from: ${error}"
}
