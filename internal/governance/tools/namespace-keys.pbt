control {
  name: "namespace-keys-namespace"
  msg: "The namespace whose keys these are."
}

control {
  name: "namespace-keys-name"
  msg: "The key's name, e.g. openrouter."
}

control {
  name: "keys"
  msg: "A namespace's keys: set by its owner, ROOT or SUPER, handed to the harness the node starts for the namespace, and never answered back."
}

control {
  name: "keys-list"
  msg: "The names of the namespace's keys, who set each and when. A value is never answered."
}

control {
  name: "keys-set"
  msg: "Sets a key of the namespace to a value, sealed. Set by the namespace's owner, ROOT or SUPER, never by a token or a connector."
}

control {
  name: "keys-set-value"
  msg: "The key's value. It is sealed, and never answered back."
}

control {
  name: "keys-drop"
  msg: "Drops a key of the namespace. Dropped by the namespace's owner, ROOT or SUPER, never by a token or a connector."
}
