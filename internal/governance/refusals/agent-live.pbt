control {
  name: "no-element-is-named"
  msg: "no element is named"
}

control {
  name: "method-not-allowed"
  msg: "method not allowed"
}

control {
  name: "live-tails-the-stream-a-turn-prints"
  msg: "live tails the stream a turn prints to, and only Claude Code prints to one: harness is claude, and ${harness} was sent"
}

control {
  name: "mark-is-where-in-the-stream-to"
  msg: "mark is where in the stream to read from, a whole number, and ${from} is not"
}

control {
  name: "is-not-in-a-turn-in-claude"
  msg: "${called} is not in a turn in Claude Code, so there is no stream to tail"
}
