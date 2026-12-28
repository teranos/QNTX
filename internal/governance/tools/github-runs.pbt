control {
  name: "github-runs-runs"
  msg: "Turn starting runners of one job each, at the runner's path, for jobs waiting under ${backlog-prefix} on or off for this node, and say what the machine serves and as whom. Given only enabled, the rest stays as it is. Refused when turned on where the node names no etcd."
}

control {
  name: "runs-enabled"
  msg: "true or false."
}

control {
  name: "runs-labels"
  msg: "The labels this machine serves besides self-hosted, comma separated."
}

control {
  name: "runs-user"
  msg: "Who a runner runs as; empty is the node's own user."
}

control {
  name: "runs-slice"
  msg: "The systemd slice a runner runs in; empty is the node's own."
}

control {
  name: "runs-later"
  msg: "The labels this machine serves only for a job that has waited ${after}, comma separated: work another machine does better while it is there."
}
