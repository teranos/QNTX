control {
  name: "embeddings-are-not-served-on-this-node"
  msg: "embeddings are not served on this node yet"
}

control {
  name: "what-was-sent-to-does-not-write"
  msg: "what was sent to ${name} does not write as JSON: ${error}"
}

control {
  name: "could-not-be-asked"
  msg: "${name} could not be asked: ${error}"
}
