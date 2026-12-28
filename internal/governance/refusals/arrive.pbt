control {
  name: "the-body-did-not-parse-as-json"
  msg: "the body did not parse as JSON"
}

control {
  name: "the-email-is-longer-than-320-characters"
  msg: "the email is longer than 320 characters"
}

control {
  name: "the-email-did-not-parse"
  msg: "the email did not parse"
}

control {
  name: "the-phone-number-is-longer-than-64"
  msg: "the phone number is longer than 64 characters"
}

control {
  name: "the-phone-number-did-not-parse"
  msg: "the phone number did not parse: ${typed-phone}"
}

control {
  name: "user-was-not-written"
  msg: "User ${id} was not written"
}

control {
  name: "the-display-name-is-longer-than-64"
  msg: "the display_name is longer than 64 characters"
}

control {
  name: "the-display-name-is-already-set"
  msg: "the display_name is already set"
}

control {
  name: "is-not-available"
  msg: "${root-name} is not available"
}

control {
  name: "no-session"
  msg: "no session"
}

control {
  name: "the-user-store-did-not-answer-for"
  msg: "the User store did not answer for ${route}"
}

control {
  name: "no-user-holds"
  msg: "no User holds ${route}"
}
