control {
  name: "no-plugin-holds-rooms-on-this-node"
  msg: "no plugin holds rooms on this node: ${error}"
}

control {
  name: "no-plugin-holds-rooms-on-this-node-2"
  msg: "no plugin holds rooms on this node: a plugin holds them by declaring rooms_provider"
}

control {
  name: "several-plugins-hold-rooms-name-one"
  msg: "several plugins hold rooms: ${holders}; name one"
}

control {
  name: "holds-no-rooms-does"
  msg: "${name} holds no rooms; ${holders} does"
}

control {
  name: "did-not-list-its-rooms"
  msg: "${name} did not list its rooms: ${error}"
}

control {
  name: "limit-is-a-whole-number-from-0"
  msg: "limit is a whole number from 0 to ${max-int32}, and ${sent} is not"
}

control {
  name: "name-at-least-one-agent-to-wake"
  msg: "name at least one agent to wake"
}
