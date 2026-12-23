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
