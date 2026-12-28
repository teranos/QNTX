control {
  name: "i"
  msg: "The person asking: the namespace they stand in, and a step to another."
}

control {
  name: "i-standing"
  msg: "Where the person asking stands: the namespace their writes land in and the namespaces bar draws."
}

control {
  name: "i-step"
  msg: "Move the person asking to a namespace. A person whose admission reaches one namespace stays in that one."
}

control {
  name: "i-step-namespace"
  msg: "The namespace to stand in. One the node serves and has not switched off."
}

control {
  name: "i-reaches"
  msg: "Of the paths asked, the ones the person asking reaches: the gate's own answer, path by path. The table itself is never answered."
}

control {
  name: "i-reaches-paths"
  msg: "The paths asked about, as the reach table names them, separated by commas."
}

control {
  name: "i-name"
  msg: "Assign the agent asking a name, held by its own DID and by no other agent on this node. A name another agent holds is refused as taken: ask again with another. Asked again with the name it holds, it answers the same. Asked for another, it takes that one in place of the name it held, which is free for another agent from then on."
}

control {
  name: "i-name-name"
  msg: "The name asked for: one, two or three words, each a capital letter and then lowercase letters, as Alder or Ada Lovelace. No number and no other character; 64 characters at most, and not root."
}

control {
  name: "i-name-given"
  msg: "Who gave the name: user when the person said it, itself when the agent chose it, harness when it is what its harness calls the session. Not sent, the line says nothing of it."
}
