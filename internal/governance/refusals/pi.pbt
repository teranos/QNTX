control {
  name: "pi-is-still-being-built"
  msg: "Pi is still being built"
}

control {
  name: "this-nodes-am-toml-names-no-pi"
  msg: "this node's am.toml names no Pi for the Node Agent ([agent.root.pi]), so it does not run in Pi"
}

control {
  name: "no-plugin-on-this-node-runs-pi"
  msg: "no plugin on this node runs Pi, so no agent runs in it, the Node Agent nor a namespace's: a plugin named pi runs it by declaring harness_provider"
}

control {
  name: "the-agent-of-in-pi-names-provider"
  msg: "the agent of ${namespace} in Pi names provider ${provider}, which is none Pi is run at"
}

control {
  name: "the-agent-of-in-pi-makes-its"
  msg: "the agent of ${namespace} in Pi makes its model calls on the namespace's ${provider} key: ${error}"
}
