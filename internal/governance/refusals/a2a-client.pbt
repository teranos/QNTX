control {
  name: "the-card-at-is-no-lf-a2a"
  msg: "the card at ${sent} is no lf.a2a.v1.AgentCard: ${error}"
}

control {
  name: "what-was-sent-is-no"
  msg: "what was sent is no ${full-name}: ${error}"
}

control {
  name: "did-not-answer-within"
  msg: "${agent} did not answer ${rpc} within ${agent-turn-timeout}"
}

control {
  name: "had-not-answered-when-its-caller-stopped"
  msg: "${agent} had not answered ${rpc} when its caller stopped waiting: ${error}"
}

control {
  name: "answered"
  msg: "${agent} answered ${rpc}: ${error}"
}

control {
  name: "is-sent-as-the-json-of-and"
  msg: "${field} is sent as the JSON of ${full-name}, and what was sent is not JSON"
}

control {
  name: "an-agent-is-named-by-a-peer"
  msg: "an agent is named by a peer, by a card, or by the tenant it is served at on this node"
}

control {
  name: "nodes-peers-names-no"
  msg: "nodes.peers names no ${label}"
}

control {
  name: "no-a2a-client-speaks-to"
  msg: "no A2A client speaks to ${name}: ${error}"
}

control {
  name: "is-no-http-or-https-url-a"
  msg: "${at} is no http or https URL a card is read from"
}

control {
  name: "the-card-at-was-not-resolved"
  msg: "the card at ${at} was not resolved: ${error}"
}
