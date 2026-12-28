control {
  name: "answers-post-and-this-was"
  msg: "${approvals-answer-path} answers POST, and this was ${method}"
}

control {
  name: "an-approval-is-answered-by-the-logged"
  msg: "an approval is answered by the logged-in human, and nobody is logged in"
}

control {
  name: "an-approval-is-answered-by-the-logged-2"
  msg: "an approval is answered by the logged-in human, not by ${admitted}"
}

control {
  name: "approvals-are-roots-and-this-session-is"
  msg: "approvals are ROOT's, and this session is ${level-name}"
}

control {
  name: "what-was-sent-is-not-a-json"
  msg: "what was sent is not a JSON object naming subject, sha, option and said: ${error}"
}

control {
  name: "no-press-says-of"
  msg: "no press says ${said} of ${option}"
}

control {
  name: "waits-on-nobody"
  msg: "${subject} waits on nobody"
}

control {
  name: "moved-it-waits-at-and-the-press"
  msg: "${subject} moved: it waits at ${sha}, and the press was about ${sha2}"
}

control {
  name: "cannot-be-decided-until-every-check-on"
  msg: "${subject} cannot be decided until every check on ${sha} has passed"
}
