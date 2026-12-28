control {
  name: "github-enabled"
  msg: "true or false."
}

control {
  name: "github"
  msg: "The node's GitHub: the GitHubService it spends, the switch that turns GitHub off on the node entirely, and the Actions runner whose builds it runs."
}

control {
  name: "github-status"
  msg: "The node's GitHub: whether it is on, each namespace that has it with whether its token works and where it came from, and the Actions runner."
}

control {
  name: "github-webhook"
  msg: "Generate the App's webhook secret, replacing the one before, and open the webhook's path. It is shown this once, to set in the App's settings. Given a secret, keep that one instead: a node a delivery is forwarded to holds the secret of the node forwarding it."
}

control {
  name: "github-webhook-secret"
  msg: "The webhook secret of the node forwarding deliveries here. Left out, one is generated."
}

control {
  name: "github-webhook-path"
  msg: "Set where the App's webhook URL points on this node, under ${github-webhook-prefix}. The secret stays as it is."
}

control {
  name: "github-webhook-path-path"
  msg: "A path under ${github-webhook-prefix}."
}

control {
  name: "github-node"
  msg: "Turn GitHub on or off for the node entirely."
}

control {
  name: "github-from"
  msg: "Set which GitHub a namespace spends: the system namespace's, or its own."
}

control {
  name: "github-from-namespace"
  msg: "A namespace the node serves, other than system."
}

control {
  name: "github-from-from"
  msg: "${git-hub-from-system} or ${git-hub-from-namespace}."
}

control {
  name: "github-runner"
  msg: "Set where the Actions runner is and turn taking its plugin builds on or off. Refused when turned on where there is no runner."
}

control {
  name: "github-runner-path"
  msg: "The runner's directory, the one holding .runner."
}
