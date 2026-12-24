control {
  name: "a-transcript-is-read-from-where-its"
  msg: "a transcript is read from where its caller stands, and this asking carried no request"
}

control {
  name: "a-name-is-read-from-the-namespace"
  msg: "a name is read from the namespace ${ground-namespace}, and neither this node nor a peer of it serves you that"
}

control {
  name: "no-namespace-to-read-transcripts-from"
  msg: "no namespace to read transcripts from: ${error}"
}

control {
  name: "limit-is-a-whole-number-and-is"
  msg: "limit is a whole number, and ${sent} is not"
}

control {
  name: "could-not-read"
  msg: "could not read ${predicate}: ${error}"
}

control {
  name: "is-asked-as-whoever-asks-and-this"
  msg: "${label} is asked as whoever asks, and this came through no gate"
}

control {
  name: "answered-what-is-no-transcript"
  msg: "${label}/${ground-namespace} answered what is no transcript: ${error}"
}

control {
  name: "answered-3"
  msg: "${name}/${ground-namespace} answered ${status}: ${body}"
}

control {
  name: "session-is-held-nowhere-here-and-not"
  msg: "session ${session} is held nowhere here, and not every peer could be asked: ${unasked}"
}

control {
  name: "could-not-read-session"
  msg: "could not read session ${session}: ${error}"
}

control {
  name: "the-namespace-answered-what-is-no-transcript"
  msg: "${ground-namespace} answered what is no transcript"
}
