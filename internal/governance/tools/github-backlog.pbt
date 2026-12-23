control {
  name: "github-backlog-backlog"
  msg: "Turn placing each job GitHub says waits for a machine into etcd, under ${backlog-prefix}, on or off for this node. Refused when turned on where the node names no etcd."
}

control {
  name: "backlog-enabled"
  msg: "true or false."
}
