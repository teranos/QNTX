control {
  name: "no-user-id-in"
  msg: "no User id in ${path}"
}

control {
  name: "no-such-verb-on-a-user"
  msg: "no such verb on a User: ${verb}"
}

control {
  name: "a-user-is-named-by-root"
  msg: "a User is named by ROOT"
}

control {
  name: "the-body-is-not-a-json-object"
  msg: "the body is not a JSON object of display_name"
}

control {
  name: "display-name-is-one-line-of-text"
  msg: "display_name is one line of text"
}

control {
  name: "a-users-level-is-set-by-root"
  msg: "a User's level is set by ROOT"
}

control {
  name: "the-body-is-not-a-json-object-2"
  msg: "the body is not a JSON object of level"
}

control {
  name: "a-user-is-one-of-not"
  msg: "a User is one of ${user-levels-said}, not ${level}"
}

control {
  name: "there-is-one-root-user-and-root"
  msg: "there is one ROOT User, and ROOT stays ROOT"
}

control {
  name: "user-is-already"
  msg: "User ${id} is ${from} already"
}
