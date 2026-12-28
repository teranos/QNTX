control {
  name: "deploys"
  msg: "A deploy asked of a node of the cluster: the mycelia of the machine it runs on puts a project's pull request, or what its pbt follows again."
}

control {
  name: "deploys-ask"
  msg: "Asks a node to deploy a pull request of a project, or main again, and waits to say what came of it. The mycelia of the machine that runs the node takes the ask from the cluster's etcd; mycelia runs, on that machine, says what was put."
}

control {
  name: "deploys-ask-node"
  msg: "The node, by its name: the name a machine's pbt gives the project's service there, devkq, or the machine's own name, T."
}

control {
  name: "deploys-ask-project"
  msg: "The project, as owner/name on GitHub: teranos/QNTX."
}

control {
  name: "deploys-ask-pull"
  msg: "The pull request's number, or main for what the node's pbt follows."
}

control {
  name: "deploys-ask-key"
  msg: "The key in etcd the ask was written to."
}

control {
  name: "deploys-ask-asked"
  msg: "The number, or main."
}

control {
  name: "deploys-ask-id"
  msg: "The asking's id, which what came of it carries."
}

control {
  name: "deploys-ask-taken"
  msg: "Whether the machine's mycelia took the ask within the wait. Not taken, the ask stays in etcd until it does, for a day at the most."
}

control {
  name: "deploys-ask-done"
  msg: "Whether mycelia does what was asked."
}

control {
  name: "deploys-ask-said"
  msg: "What mycelia said of it, or why it was not taken."
}

control {
  name: "deploys-ask-machine"
  msg: "The machine whose mycelia took it."
}

control {
  name: "deploys-ask-at"
  msg: "When it took it, in UTC."
}
