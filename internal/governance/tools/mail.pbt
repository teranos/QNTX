control {
  name: "mail"
  msg: "Mail the node sends on plugins' behalf: every mail sent or refused, one mail whole, the templates mail is filled from, the account it goes through, and the weekly report to ROOT."
}

control {
  name: "mail-sent"
  msg: "Every mail the node sent on a plugin's behalf, and every one the transport refused, newest first."
}

control {
  name: "mail-sent-limit"
  msg: "How many mails at most. Naming none is one hundred."
}

control {
  name: "mail-templates"
  msg: "The templates mail is filled from: QNTX's neutral and dark ones, and the newest each plugin set under each name."
}

control {
  name: "mail-account"
  msg: "What the node sends mail through: the address it sends from, whether SES is enabled in am.toml, and what SES says of the account now."
}

control {
  name: "mail-report"
  msg: "Send the weekly report to the ROOT User now: the one the node sends on its own schedule (ADR-042)."
}

control {
  name: "mail-message"
  msg: "One mail whole, as it was sent: who it went to and from, its subject, its html and text, and the images the html shows."
}

control {
  name: "mail-message-id"
  msg: "The mail's attestation, as the sent list names it."
}

control {
  name: "mail-message-user"
  msg: "The User it went to, as the sent list names it."
}
