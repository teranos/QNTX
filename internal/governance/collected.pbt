control {
  name: "released-by-itself"
  msg: "Released by itself, as it was due"
}

control {
  name: "released-by-root"
  msg: "ROOT released this to you"
}

control {
  name: "released-by"
  msg: "${by} released this to you"
}

control {
  name: "released-by-a-person"
  msg: "A person released this to you"
}

control {
  name: "released-from"
  msg: "from ${from}"
}

control {
  name: "said-once"
  msg: "${who} said it ${when}."
}

control {
  name: "said-more-than-once"
  msg: "${who} said it, the first ${when}."
}

control {
  name: "a-person-changed-some"
  msg: "A person changed what is marked so."
}

control {
  name: "changed-by-a-person"
  msg: "changed by a person"
}

control {
  name: "said-in-the-room-before"
  msg: "(Said in ${room} before this, since ${since}, is in the room, and not here: read it there.)"
}
