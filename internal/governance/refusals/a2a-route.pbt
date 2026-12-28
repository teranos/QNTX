control {
  name: "the-card-was-not-written-in-0"
  msg: "the card was not written in 0.3: ${error}"
}

control {
  name: "the-card-was-not-signed"
  msg: "the card was not signed: ${error}"
}

control {
  name: "an-a2a-call-reached-the-node-through"
  msg: "an A2A call reached the node through no exchange"
}

control {
  name: "the-request-body-is-more-than-the"
  msg: "the request body is more than the ${tenant-body-most} bytes an agent at a tenant takes"
}

control {
  name: "whether-an-agent-is-served-at-tenant"
  msg: "whether an agent is served at tenant ${tenant} was not answered: ${error}"
}

control {
  name: "no-agent-is-served-at-tenant"
  msg: "no agent is served at tenant ${tenant}${tenant2}"
}

control {
  name: "is-asked-of-the-peer-that-serves"
  msg: "${operation} is asked of the peer that serves ${tenant}"
}

control {
  name: "the-card-of-is-not-one-a2a"
  msg: "the card of ${called} is not one a2a-go enforces: ${error}"
}

control {
  name: "a-message-sent-to-is-the-users"
  msg: "a message sent to ${called} is the user's, and this one's role is ${role}"
}

control {
  name: "is-told-in-which-acceptedoutputmodes-does-not"
  msg: "${called} is told in ${text-plain}, which acceptedOutputModes ${accepted-output-modes} does not take"
}

control {
  name: "gives-none-of-which-acceptedoutputmodes-takes"
  msg: "${called} gives ${turn-modes}, none of which acceptedOutputModes ${accepted-output-modes} takes"
}

control {
  name: "task-is-no-task-of"
  msg: "task ${task-id} is no task of ${called}"
}

control {
  name: "task-is-a-task-of-is-one"
  msg: "task ${id} is ${state}: a task of ${called} is one turn, which takes nothing more once it is said"
}

control {
  name: "the-extended-agent-card-is-given-to"
  msg: "the extended agent card is given to a caller the node admitted, and this one came through no gate"
}

control {
  name: "the-signum-has-no-say-to-describe"
  msg: "the ${signum} signum has no say to describe ${agent} by"
}

control {
  name: "the-agent-of-was-not-read"
  msg: "the agent of ${namespace} was not read: ${error}"
}

control {
  name: "opted-into-no-agent"
  msg: "${namespace} opted into no agent"
}
