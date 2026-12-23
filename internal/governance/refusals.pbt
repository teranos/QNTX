control {
  name: "a-persons-to-do"
  msg: "${what} is a person's to do in their own session; an agent says something to another with a2a SendMessage, where it is collected for the person to release"
}

control {
  name: "to-an-elements-agent"
  msg: "saying something to an element's agent"
}

control {
  name: "to-a-namespace-agent"
  msg: "saying something to a namespace agent"
}

control {
  name: "posting-in-a-room"
  msg: "posting in a room"
}

control {
  name: "waking-agents-in-a-room"
  msg: "waking agents in a room"
}

control {
  name: "collected-not-said-now"
  msg: "collected for ${agent}, not said to it now: what agents say to an agent is delivered together, here no sooner than ${due}, or when a person releases it (collected list)"
}

control {
  name: "collected-through-a-connector"
  msg: "collected ${what} is a person's to say in their own session, and this asks through a connector"
}

control {
  name: "collected-as-an-agent"
  msg: "collected ${what} is a person's to say, and this asks as an agent"
}

control {
  name: "to-itself"
  msg: "${agent} does not speak to itself: it is in the turn that asked"
}

control {
  name: "name-taken"
  msg: "${name} is taken: another agent holds it. Ask again with another name."
}

control {
  name: "name-one-line"
  msg: "a name is one line of text"
}

control {
  name: "name-too-long"
  msg: "the name is longer than ${most} characters"
}

control {
  name: "name-not-available"
  msg: "${name} is not available"
}

control {
  name: "name-words"
  msg: "a name is one, two or three words"
}

control {
  name: "name-word"
  msg: "a name is one, two or three words, each a capital letter and then lowercase letters, with a vowel to say it by: ${word} is not one"
}

control {
  name: "approval-answered-by"
  msg: "an approval is answered by the logged-in human, not by ${who}"
}

control {
  name: "session-answered-by"
  msg: "a session that waits on a person is answered by the logged-in human, not by ${who}"
}

control {
  name: "memory-of-nothing"
  msg: "a memory says something, and this said nothing: memory forget removes one"
}

control {
  name: "login-not-begun"
  msg: "no sign-in is begun to finish: call login without a code, sign in at the URL it gives, and hand the code back here"
}
