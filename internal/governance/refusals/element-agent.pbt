control {
  name: "an-element-is-named-by-its-id"
  msg: "an element is named by its id, and ${element} is a path"
}

control {
  name: "this-node-has-no-key-of-its-2"
  msg: "this node has no key of its own to derive the agent of ${element} from"
}

control {
  name: "the-agent-of-has-no-key-of-2"
  msg: "the agent of ${element} has no key of its own: ${error}"
}

control {
  name: "the-agent-of-was-not-written-down"
  msg: "the agent of ${element} was not written down: ${error}"
}

control {
  name: "the-agent-of-speaks-for-nobody-so-2"
  msg: "the agent of ${element} speaks for nobody, so it would reach none of the node's sigils: ${error}"
}

control {
  name: "the-agent-of-has-no-door-to-2"
  msg: "the agent of ${element} has no door to the node: ${error}"
}

control {
  name: "the-element-agents-under-did-not-list"
  msg: "the element agents under ${elements-home} did not list: ${error}"
}

control {
  name: "did-not-read"
  msg: "${name} did not read: ${error}"
}

control {
  name: "what-is-at-anthropic-did-not-read"
  msg: "what ${element} is at Anthropic did not read: ${error}"
}

control {
  name: "what-is-at-anthropic-did-not-parse"
  msg: "what ${element} is at Anthropic did not parse: ${error}"
}

control {
  name: "the-sessions-of-at-anthropic-did-not"
  msg: "the Sessions of ${element} at Anthropic did not list: ${error}"
}

control {
  name: "no-session-is-named"
  msg: "no Session is named"
}

control {
  name: "runs-at-no-console-so-it-has"
  msg: "${element} runs at no Console, so it has no Session to pick: ${error}"
}

control {
  name: "the-console-holds-no-session"
  msg: "the Console holds no Session ${picked}: ${error}"
}

control {
  name: "session-is-not-s-it-is-agent"
  msg: "Session ${picked} is not ${element}'s: it is agent ${id}'s"
}

control {
  name: "is-answering-its-session-is-picked-between"
  msg: "${element} is answering; its Session is picked between turns"
}

control {
  name: "the-session-picked-for-was-not-kept"
  msg: "the Session picked for ${element} was not kept: ${error}"
}

control {
  name: "is-answering-a-new-conversation-is-begun"
  msg: "${called} is answering; a new conversation is begun between turns"
}

control {
  name: "the-conversation-of-was-not-forgotten"
  msg: "the conversation of ${called} was not forgotten: ${error}"
}

control {
  name: "answered-in-as-no-coding-agent-harness"
  msg: "${called} answered in ${called2} as no Coding Agent Harness this node runs"
}

control {
  name: "the-elements-agent-said-who-it-is"
  msg: "the element's agent said who it is in ${called} as no Coding Agent Harness this node runs"
}
