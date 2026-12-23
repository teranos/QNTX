control {
  name: "answers-post-and-this-was-4"
  msg: "${sessions-answer-path} answers POST, and this was ${method}"
}

control {
  name: "a-session-that-waits-on-a-person"
  msg: "a session that waits on a person is answered by the logged-in human, and nobody is logged in"
}

control {
  name: "a-session-that-waits-on-a-person-2"
  msg: "a session that waits on a person is answered by the logged-in human, not by ${admitted}"
}

control {
  name: "the-agents-sessions-are-roots-and-this"
  msg: "the agents' sessions are ROOT's, and this session is ${level-name}"
}

control {
  name: "what-was-sent-is-not-a-json-4"
  msg: "what was sent is not a JSON object naming terminal, since and option: ${error}"
}

control {
  name: "no-press-is-a-session-is-allowed"
  msg: "no press is ${option}: a session is allowed or denied"
}

control {
  name: "waits-on-nobody-2"
  msg: "${terminal} waits on nobody"
}

control {
  name: "waits-on-something-else-now"
  msg: "${terminal} waits on something else now: ${terminal2}"
}
