control {
  name: "answers-post-and-this-was-2"
  msg: "${github-credential-path} answers POST, and this was ${method}"
}

control {
  name: "what-was-sent-is-not-a-json-2"
  msg: "what was sent is not a JSON object naming owner and repo: ${error}"
}

control {
  name: "a-credential-is-minted-for-one-repository"
  msg: `a credential is minted for one repository, and this named owner "${owner}" and repo "${repo}"`
}

control {
  name: "no-repository-of-the-namespace"
  msg: "${repository} is no repository of the namespace that asked for it"
}
