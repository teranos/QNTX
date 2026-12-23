control {
  name: "collected-hold"
  msg: "Holds what waits for an agent: nothing collected for it is delivered before the moment said. A person's to say."
}

control {
  name: "collected-release"
  msg: "Delivers what waits for an agent now, as one thing said to it. A person's to say."
}

control {
  name: "collected-edit"
  msg: "Changes what one thing that waits says: the agent receives what the person left there. A person's to say."
}

control {
  name: "collected-later"
  msg: "Passes what waits for an agent to the next delivery: it is held one more of the agent's waits past when it was due. A person's to say."
}

control {
  name: "collected-cancel"
  msg: "Cancels what waits for an agent: it is never delivered, and each Task it was said as ends canceled. A person's to say."
}

control {
  name: "i-name"
  msg: "Assign the agent asking a name, held by its own DID and by no other agent on this node. A name another agent holds is refused as taken: ask again with another. Asked again with the name it holds, it answers the same. Asked for another, it takes that one in place of the name it held, which is free for another agent from then on."
}

control {
  name: "i-name-name"
  msg: "The name asked for: one, two or three words, each a capital letter and then lowercase letters, as Alder or Ada Lovelace. No number and no other character; 64 characters at most, and not root."
}

control {
  name: "i-name-given"
  msg: "Who gave the name: user when the person said it, itself when the agent chose it, harness when it is what its harness calls the session. Not sent, the line says nothing of it."
}

control {
  name: "mcp-connect-authorize"
  msg: "Where a person at ROOT says yes, in a browser logged in here. An agent hands it to them. Empty when the server asked for none."
}

control {
  name: "approvals"
  msg: "Approvals: every pull request against main that waits on ROOT, with the checks on its head and what stands. The answer is the human's, through the approvals element, and no sigil."
}

control {
  name: "memory-write"
  msg: "Writes one memory whole, as a note in the store. Written by an agent, it stands inside 「 」 with the agent's name first, and the node sees to that; written by a person, it is as they wrote it."
}

control {
  name: "claude-login"
  msg: "Signs the agent in to Claude Code, by Claude Code's own flow. Called without a code it begins a sign-in and gives the URL to sign in at; called with the code shown there it finishes the sign-in. The node holds no credential: what the sign-in leaves is in the agent's own config dir."
}
