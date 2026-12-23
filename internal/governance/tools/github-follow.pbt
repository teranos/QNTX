control {
  name: "github-follow-follow"
  msg: "Set what a push to a repo's branch dispatches: a workflow, run by the node's own GitHub when the push reaches the App's webhook. Turned off, the push dispatches nothing."
}

control {
  name: "follow-repo"
  msg: "The repository the push lands on, with its host: github.com/owner/repo."
}

control {
  name: "follow-branch"
  msg: "The branch the push lands on."
}

control {
  name: "follow-dispatches"
  msg: "The repository whose workflow is dispatched, with its host: github.com/owner/repo."
}

control {
  name: "follow-workflow"
  msg: "The workflow's file name, as in deploy.yml."
}

control {
  name: "follow-ref"
  msg: "The branch of dispatches the workflow runs from."
}

control {
  name: "follow-inputs"
  msg: "The workflow's inputs as a JSON object of strings; {} for none."
}

control {
  name: "follow-enabled"
  msg: "true or false."
}

control {
  name: "follow-follow"
  msg: "The follow as it now stands."
}
