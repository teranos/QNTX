control {
  name: "is-not-asked-over-the-plugin-surface"
  msg: "${signum} ${name} is not asked over the plugin surface"
}

control {
  name: "store-token-names-no-open-sigil-call"
  msg: "store_token names no open sigil call a caller made, so ${signum} ${name} has nobody to be asked as"
}

control {
  name: "no-asking-of-was-made"
  msg: "no asking of ${signum} ${name} was made: ${error}"
}

control {
  name: "is-not-yours-to-ask"
  msg: "${signum} ${name} is not yours to ask: ${body}"
}

control {
  name: "has-nothing-that-answers-it"
  msg: "${signum} ${name} has nothing that answers it"
}

control {
  name: "the-node-serves-no-sigil-of"
  msg: "the node serves no sigil ${name} of ${signum}"
}
