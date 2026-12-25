control {
  name: "this-node-has-no-login-so-nobody"
  msg: "this node has no login, so nobody reaches anything by a line"
}

control {
  name: "is-roots-to-write-and-this-admission-2"
  msg: "${subject} is ROOT's to write, and this admission is ${level-name}"
}

control {
  name: "this-node-holds-no-store-to-write"
  msg: "this node holds no store to write the line in"
}

control {
  name: "the-line-was-not-written"
  msg: "the line was not written: ${error}"
}

control {
  name: "the-line-is-stored-and-not-served"
  msg: "the line ${id} is stored and not served; what the node serves is unchanged: ${error}"
}
