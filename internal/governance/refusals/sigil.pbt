control {
  name: "takes-as-a-list-and-what-was"
  msg: "${sigil} takes ${param} as a list, and what was sent is not one."
}

control {
  name: "takes-as-and-what-was-sent-is"
  msg: "${sigil} takes ${param} as ${kind}, and what was sent is not."
}

control {
  name: "takes-as-a-count-and-is-not"
  msg: "${sigil} takes ${param} as a count, and ${read} is not one."
}

control {
  name: "needs"
  msg: "${sigil} needs ${param}: ${says}"
}

control {
  name: "one-of"
  msg: " One of ${one-of}."
}

control {
  name: "takes-as-one-of-and-is-not"
  msg: "${sigil} takes ${param} as one of ${one-of}, and ${value} is not one."
}
