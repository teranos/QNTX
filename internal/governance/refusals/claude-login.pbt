control {
  name: "this-node-has-no-claude-code-to-2"
  msg: "this node has no Claude Code to sign in to: ${error}"
}

control {
  name: "no-sign-in-is-begun-to-finish"
  msg: "no sign-in is begun to finish: call login without a code, sign in at the URL it gives, and hand the code back here"
}

control {
  name: "the-sign-in-begun-before-was-not"
  msg: "the sign-in begun before was not ended, so none begins over it: ${error}"
}

control {
  name: "the-sign-in-whose-window-closed-was"
  msg: "the sign-in whose window closed was not ended, so none begins over it: ${error}"
}

control {
  name: "the-sign-in-did-not-begin"
  msg: "the sign-in did not begin: ${error}"
}
