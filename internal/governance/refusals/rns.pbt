control {
  name: "this-node-names-no-remote-notification-service"
  msg: "this node names no remote-notification-service: am.toml's [rns] origin is empty"
}

control {
  name: "am-tomls-rns-origin"
  msg: "am.toml's [rns] origin ${origin}: ${error}"
}

control {
  name: "this-node-has-no-key-of-its-3"
  msg: "this node has no key of its own to derive ${agent}'s key for the service from"
}

control {
  name: "an-activity-is-an-agents-and-nobody"
  msg: "an activity is an agent's, and nobody the node admitted asks"
}

control {
  name: "an-activity-is-an-agents-asked-by"
  msg: "an activity is an agent's, asked by its own DID: ${says}"
}

control {
  name: "the-service-did-not-answer"
  msg: "the service did not answer ${rpc}: ${error}"
}
