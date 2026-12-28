control {
  name: "the-google-account-you-said-yes-with"
  msg: "The Google account you said yes with has no open billing account, so ${project} cannot be linked to one. Open one, then try again."
}

control {
  name: "the-google-account-you-said-yes-with-2"
  msg: "The Google account you said yes with has several open billing accounts: ${names}. Link the one for ${project}, then try again."
}

control {
  name: "connect-this-node-to-google-cloud-first"
  msg: "Connect this node to Google Cloud first, in Node Connectors."
}

control {
  name: "has-no-billing-account-linked-so-there"
  msg: "${project} has no billing account linked, so there are no costs to watch. Link one, then try again."
}

control {
  name: "has-no-budget-so-nothing-reports-what"
  msg: "${account} has no budget, so nothing reports what it costs. Make one, then try again."
}

control {
  name: "amount-is-a-number-in-the-budgets"
  msg: "amount is a number, in the budget's currency, and zero takes the limit off"
}

control {
  name: "nothing-spends-at-google-as-node-or"
  msg: "nothing spends at Google as ${item}: node, or a namespace whose key was made there"
}

control {
  name: "per-is-period-or-day-and-this"
  msg: "per is period or day, and this is ${sent}"
}
