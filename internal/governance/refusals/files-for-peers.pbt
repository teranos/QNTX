control {
  name: "a-node-asks-by-signing-as-its"
  msg: "a node asks by signing as its did:key, and this carried no client assertion"
}

control {
  name: "the-asking-node-did-not-prove-itself"
  msg: "the asking node did not prove itself"
}

control {
  name: "only-a-node-is-vouched-for-to"
  msg: "only a node is vouched for to a peer"
}

control {
  name: "no-peer-is-called"
  msg: "no peer is called ${}"
}

control {
  name: "brings-a-file-to-itself"
  msg: "${label} brings a file to itself"
}

control {
  name: "this-node-did-not-sign-for-to"
  msg: "this node did not sign for ${label} to ${label2}"
}
