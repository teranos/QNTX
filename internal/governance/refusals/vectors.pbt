control {
  name: "the-node-runs-no-services-for-plugins"
  msg: "the node runs no services for plugins, so no vector search"
}

control {
  name: "the-node-runs-no-vector-search-service"
  msg: "the node runs no vector search service"
}

control {
  name: "the-node-runs-no-services-for-plugins-2"
  msg: "the node runs no services for plugins, so no embedding"
}

control {
  name: "the-node-runs-no-embedding-service"
  msg: "the node runs no embedding service"
}

control {
  name: "does-not-read"
  msg: "${param} does not read: ${error}"
}

control {
  name: "is-which-is-more-than-an-index"
  msg: "${param} is ${sent}, which is more than an index takes"
}

control {
  name: "a-vector-was-sent-with-no-id"
  msg: "a vector was sent with no id"
}
