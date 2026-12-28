control {
  name: "this-door-is-reached-by-its-agent"
  msg: "this door is reached by its agent alone"
}

control {
  name: "who-this-agent-speaks-for-was-not"
  msg: "who this agent speaks for was not read: ${error}"
}

control {
  name: "this-node-knows-no-root-yet-so"
  msg: "this node knows no ROOT yet, so its agent speaks for nobody: auth.root_identities names none, and its primary has said none"
}

control {
  name: "root-switched-this-agent-off"
  msg: "ROOT switched this agent off"
}

control {
  name: "the-node-does-not-serve-yet"
  msg: "the node does not serve yet"
}
