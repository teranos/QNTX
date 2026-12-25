control {
  name: "reach-path"
  msg: "What the line is about: a path, a signum, or signum:sigil, optionally after http:, mcp: or a2a:."
}

control {
  name: "reach-to"
  msg: "A role, or a level (SUPER, TOKEN, ATTESTOR, PUBLIC_REGISTRATION, ANYONE), which opens only a plugin's route or sigil the compiled table does not name."
}

control {
  name: "reach"
  msg: "Who reaches what at runtime: the reach lines in the store, granted and revoked, beside what the compiled-in table says."
}

control {
  name: "reach-list"
  msg: "Who reaches what: every runtime reach line as it was written, newest first, and what the compiled-in table says of each path."
}

control {
  name: "reach-grant"
  msg: "Open something to a role, or a plugin's route or sigil to a level, by writing a reach line. Served from the next request on."
}

control {
  name: "reach-revoke"
  msg: "Take back what a line opened, by writing the line that revokes it. What the compiled-in table opens stays."
}
