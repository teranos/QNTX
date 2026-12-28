control {
  name: "is-a-persons-to-do-in-their"
  msg: "${does} is a person's to do in their own session; an agent says something to another with a2a SendMessage, where it is collected for the person to release"
}

control {
  name: "collected-is-a-persons-to-say-in"
  msg: "collected ${does} is a person's to say in their own session, and this asks through a connector"
}

control {
  name: "collected-is-a-persons-to-say-and"
  msg: "collected ${does} is a person's to say, and this asks as an agent"
}

control {
  name: "what-waits-for-changed-since-it-was"
  msg: "what waits for ${to} changed since it was drawn: press again"
}

control {
  name: "nothing-is-collected-for"
  msg: "nothing is collected for ${name}"
}

control {
  name: "until-is-a-moment-as-rfc3339-and"
  msg: "until is a moment, as RFC3339, and this said ${sent}"
}

control {
  name: "ids-names-each-thing-said-that-goes"
  msg: "ids names each thing said that goes, separated by commas, and this names nothing in one of its places: leave it out to release everything that waits"
}

control {
  name: "id-names-one-thing-said-and-this"
  msg: "id names one thing said, and this is nothing but space: leave it out to cancel everything that waits"
}

control {
  name: "nothing-that-waits-for-is"
  msg: "nothing that waits for ${sent} is ${id}"
}

control {
  name: "a-person-canceled-it-before-it-was"
  msg: "a person canceled it before it was delivered to ${called}"
}

control {
  name: "task-did-not-end-canceled-so-what"
  msg: "Task ${task} did not end canceled, so what it was said as still waits: ${error}"
}

control {
  name: "nothing-that-waits-for-is-2"
  msg: "nothing that waits for ${sent} is ${sent2}"
}
