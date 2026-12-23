control {
  name: "transcripts"
  msg: "What was said and done in each agent session Ground recorded, read from the namespace the caller stands in."
}

control {
  name: "transcripts-read"
  msg: "Every session Ground recorded here, newest first, as turns: what the person asked, what the agent answered, the tools it reached for, what Ground's controls said, what governed the agent where the node ran it, what a rite found, and an API error in the words it came in."
}

control {
  name: "transcripts-read-session"
  msg: "One session, by its id."
}

control {
  name: "transcripts-read-name"
  msg: "One session, by the name it was last given (ground name). Not with session."
}

control {
  name: "transcripts-read-limit"
  msg: "How many sessions, newest first."
}
