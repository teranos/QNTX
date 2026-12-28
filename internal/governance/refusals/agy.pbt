control {
  name: "agy-is-still-being-fetched"
  msg: "agy is still being fetched"
}

control {
  name: "this-nodes-am-toml-names-no-agy"
  msg: "this node's am.toml names no agy for the Node Agent ([agent.root.agy]), so it does not run in agy"
}

control {
  name: "this-node-holds-no-agy-so-the"
  msg: "this node holds no agy, so the Node Agent does not run in it"
}

control {
  name: "agy-runs-as-the-node-at-google"
  msg: "agy runs as the node at Google Cloud, and this node is not connected to it: ROOT connects it from Node Connectors"
}

control {
  name: "this-node-may-not-call-vertex-ai"
  msg: "this node may not call Vertex AI yet: ROOT presses Connect agy under Google Cloud in Node Connectors"
}

control {
  name: "what-costs-at-google-cloud-is-halted"
  msg: "what costs at Google Cloud is halted, so agy does not run: ${why}"
}

control {
  name: "this-node-has-no-agy-to-run"
  msg: "this node has no agy to run: ${error}"
}

control {
  name: "is-said-nothing-until-it-runs-under"
  msg: "${called} is said nothing until it runs under ground: ${error}"
}
