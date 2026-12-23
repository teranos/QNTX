control {
  name: "only-a-node-asks-github-through-this"
  msg: "only a node asks GitHub through this one"
}

control {
  name: "this-node-asks-for-a-peer-and"
  msg: "this node asks ${peers-git-hub-api} for a peer and nothing else"
}
