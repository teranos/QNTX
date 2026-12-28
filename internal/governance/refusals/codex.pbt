control {
  name: "codex-is-still-being-fetched"
  msg: "codex is still being fetched"
}

control {
  name: "this-nodes-am-toml-names-no-codex"
  msg: "this node's am.toml names no codex for the Node Agent ([agent.root.codex]), so it does not run in codex"
}

control {
  name: "this-node-holds-no-codex-so-the"
  msg: "this node holds no codex, so the Node Agent does not run in it"
}

control {
  name: "this-node-knows-no-url-of-its"
  msg: "this node knows no URL of its own, where codex reaches its gateway"
}

control {
  name: "this-node-has-no-codex-to-run"
  msg: "this node has no codex to run: ${error}"
}
