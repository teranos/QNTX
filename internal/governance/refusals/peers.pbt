control {
  name: "a-request-for-a-peer-names-a"
  msg: "a request for a peer names a path on it: ${peer-path}<name>/<path>"
}

control {
  name: "no-peer-is-called-3"
  msg: "no peer is called ${name}"
}

control {
  name: "what-was-presented-here-admits-nobody"
  msg: "what was presented here admits nobody"
}

control {
  name: "this-node-did-not-sign-to-carry"
  msg: "this node did not sign to carry you to ${label}: ${error}"
}

control {
  name: "a-signature-for-is-made-for-who"
  msg: "a signature for ${label} is made for who this node admits, and nothing was presented"
}
