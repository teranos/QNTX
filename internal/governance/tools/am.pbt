control {
  name: "am-signum-name-version"
  msg: "Which build is running, in full: the whole commit, not the seven characters the connect frame sends."
}

control {
  name: "am-signum-name-node"
  msg: "What the node says of itself, as the A2A agent card the asker would be given, as a2a-go writes it."
}

control {
  name: "am-signum-name-node-card"
  msg: "The card, as a2a-go writes it."
}

control {
  name: "am-signum-name-syscap"
  msg: "What this build can do: the storage backend and the parser it was built against. What the connect frame pushes, asked for."
}

control {
  name: "am-signum-name-item"
  msg: "What one item on the status line is doing, in full: news by its id, a failing handler or watcher with its exact error, or a plugin's health."
}

control {
  name: "am-signum-name-item-name"
  msg: "The item, by the name the status line gives it."
}

control {
  name: "am-signum-name-item-name-2"
  msg: "The item, and whatever it carries in full."
}

control {
  name: "am-signum-name-ground"
  msg: "What this node does for Ground, for whoever asks: the pushes and dispatched runs it waits on in their place, what it concluded, and how many conclusions it left on the status line since it began."
}

control {
  name: "am-signum-name-ground-started"
  msg: "When this process began answering, as RFC 3339. What it left before then went with the process that left it."
}

control {
  name: "am-signum-name-ground-left"
  msg: "How many conclusions it left on the status line for the caller since then."
}

control {
  name: "am-signum-name-ground-watches"
  msg: "The standing watchers that reach ci.watch: each one's id, its name, and the predicates Ground attests that set it off."
}

control {
  name: "am-signum-name-ground-news"
  msg: "What ci.watch said for the caller, newest first: each wait and each conclusion, when it was left, until when the status line carries it, and what the item holds in full."
}

control {
  name: "am-signum-name-ground-failed"
  msg: "What ci.watch could not do in the last day, newest first: when, the exact error, and which run of it."
}

control {
  name: "am-signum-name-ground-ug"
  msg: "What the node sees of ug: when the caller's tmux bar last asked for the status line, how often since this process began and by the minute over the last hour; each session whose status line posted a usage reading in the last day, with its first, its latest and its readings by the hour; and each window ug read, with what it read over that day."
}

control {
  name: "am-signum-name-ground-comets"
  msg: "Each repository the node keeps a comet of (ADR-050), as the Ground element draws it: the repository, that it is built and observed, the heaviest build's size in MB, how often its default branch moved in the last week, and each platform's build with its sha256 digest, its bytes and when it was built."
}
