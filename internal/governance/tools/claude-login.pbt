control {
  name: "claude-login-login"
  msg: "Signs the agent in to Claude Code, by Claude Code's own flow. Called without a code it begins a sign-in and gives the URL to sign in at; called with the code shown there it finishes the sign-in. The node holds no credential: what the sign-in leaves is in the agent's own config dir."
}

control {
  name: "login-code"
  msg: "The code shown after signing in at the URL. Not sent, a sign-in is begun and the URL given."
}

control {
  name: "login-billing"
  msg: "Whose account pays: the Claude subscription, or the Console. Not sent, the subscription."
}

control {
  name: "login-url"
  msg: "Where to sign in, while a sign-in is begun and not finished. Empty once finished."
}

control {
  name: "login-signed-in"
  msg: "Whether Claude Code says the agent is signed in."
}

control {
  name: "login-auth-method"
  msg: "How it is signed in, as Claude Code names it."
}

control {
  name: "login-api-provider"
  msg: "Whose API it is signed in to, as Claude Code names it."
}
