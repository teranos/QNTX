control {
  name: "github-ask-ask"
  msg: "Asks GitHub one thing through GitHubService, as the App's installation where the repository is: a pull request opened, a branch read, a workflow run listed. github operations lists what can be asked and what each takes."
}

control {
  name: "ask-operation"
  msg: "The operation, by its name: CreateAPullRequest."
}

control {
  name: "ask-request"
  msg: `What the operation takes, as a JSON object with GitHub's own names: {"owner": "...", "repo": "..."}, and {} for an operation that takes nothing.`
}

control {
  name: "ask-installation"
  msg: "The App's installation to ask as, by its id, for what it reaches without a repository named. Empty asks as the installation where the repository is."
}

control {
  name: "ask-answer"
  msg: "What GitHub answered, as the operation gives it."
}

control {
  name: "ask-untold"
  msg: "Empty, or, when the node did not write down that the asker is involved in the pull request asked about: why, and that it is told nothing when the pull request is merged or closed."
}

control {
  name: "github-ask-operations"
  msg: "Everything github ask can be asked: each operation's name, where it goes on GitHub and the fields it takes."
}
