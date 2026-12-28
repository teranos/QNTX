control {
  name: "namespace-handlers-name"
  msg: "The namespace, by its name."
}

control {
  name: "namespaces"
  msg: "The namespaces the node keeps, who owns each, whether it is switched on and where it keeps its attestations: listed, made, given storage, switched off and on, ended, and default emptied."
}

control {
  name: "namespaces-list"
  msg: "Every namespace the node keeps, with who owns it, whether it is switched on, and the kinds it holds."
}

control {
  name: "namespaces-create"
  msg: "Make a namespace, switched on, owned by whoever asked."
}

control {
  name: "namespaces-create-name"
  msg: "The new namespace's name: one path segment."
}

control {
  name: "namespaces-store"
  msg: "Give a namespace its storage: sqlite, parquet, postgres, azuresql or firestore. A namespace begins with none, and is given storage once."
}

control {
  name: "namespaces-store-kind"
  msg: "Where its attestations are kept."
}

control {
  name: "namespaces-store-url"
  msg: "For postgres, its connection string as an ssm:// or env: reference, never the password itself. For azuresql, <server>.database.windows.net/<database>: the node logs in as itself."
}

control {
  name: "namespaces-store-project"
  msg: "For firestore, the Google project whose default database keeps it, which the node's service account may write in and set the indexes of."
}

control {
  name: "namespaces-disable"
  msg: "Switch a namespace off. Not system or default, and not the one the caller stands in."
}

control {
  name: "namespaces-enable"
  msg: "Switch a namespace back on."
}

control {
  name: "namespaces-delete"
  msg: "End a switched-off namespace, draining what it held into default. ROOT's, standing in system."
}

control {
  name: "namespaces-nuke"
  msg: "Empty default without ending it: the one place data leaves. Reached standing in system."
}
