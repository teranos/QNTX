control {
  name: "a-peer-is-spoken-to-as-the"
  msg: "a peer is spoken to as the person asking here, and this came through no gate"
}

control {
  name: "no-a2a-client-speaks-to-2"
  msg: "no A2A client speaks to ${label}: ${error}"
}

control {
  name: "serves-no-agent-at-tenant"
  msg: "${label} serves no agent at tenant ${namespace}"
}

control {
  name: "did-not-hand-over-the-card-of"
  msg: "${label} did not hand over the card of the agent of ${namespace}: ${error}"
}

control {
  name: "the-card-handed-over-for-the-agent"
  msg: "the card ${label} handed over for the agent of ${namespace} is not one it signed: ${error}"
}
