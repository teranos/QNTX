control {
  name: "node-anthropic-given"
  msg: "Whatever was copied from the Console: the node places each id in it by its kind, an fdis_ issuer, an svac_ service account, an fdrl_ rule, a UUID organization."
}

control {
  name: "anthropic"
  msg: "The node at Anthropic: its issuer and subject, the rule its identity token is traded at, and whether Anthropic accepts it. ROOT's."
}

control {
  name: "anthropic-am"
  msg: "The node's issuer and subject, the ids ROOT gave, and whether Anthropic accepts the node's identity, asked now."
}

control {
  name: "anthropic-order"
  msg: "What ROOT's agents spend first, the session or the Console, and whether the other follows once the first is exhausted."
}

control {
  name: "anthropic-order-first"
  msg: "session, the Claude subscription, or console, the node's OIDC at the Console."
}

control {
  name: "anthropic-order-then"
  msg: "Whether the other follows once the first is exhausted. Not sent, it does not."
}

control {
  name: "anthropic-cap"
  msg: "The most each Session an element's agent runs in at Anthropic may spend: it pauses there, and goes on once the cap is raised past what it spent. Set none, the node's default."
}

control {
  name: "anthropic-cap-amount"
  msg: "A number above zero in ${anthropic-cap-currency}, with at most two places after the point: 200 or 12.50. Left out, the cap is the node's default again."
}

control {
  name: "anthropic-set"
  msg: "Keeps each id of Anthropic's in what was given, placed by its kind, and asks Anthropic whether it accepts the node once the organization, the service account and the rule are known."
}
