control {
  name: "this-request-carries-no-identity-so-there"
  msg: "this request carries no identity, so there is nobody to own a namespace"
}

control {
  name: "only-a-record-elsewhere-names-a-url"
  msg: "only a postgres or azuresql record names a url, and this is ${kind}"
}

control {
  name: "an-azure-sql-record-names-its-database"
  msg: "an azuresql record names its database as <server>.database.windows.net/<database>"
}

control {
  name: "a-postgres-record-names-its-connection-string"
  msg: "a postgres record names its connection string as a ${scheme-ssm} or ${scheme-env} reference, since it carries the password"
}

control {
  name: "only-a-firestore-record-names-a-project"
  msg: "only a firestore record names a project, and this is ${kind}"
}

control {
  name: "a-firestore-record-names-its-project"
  msg: "a firestore record names the Google project whose database keeps it"
}

control {
  name: "a-namespace-begins-with-none-giving-it"
  msg: "a namespace begins with none; giving it none gives it nothing"
}

control {
  name: "ending-a-namespace-is-roots"
  msg: "ending a namespace is ROOT's"
}

control {
  name: "ending-a-namespace-is-reached-from-and"
  msg: "ending a namespace is reached from ${namespace-system}, and you stand in no namespace"
}

control {
  name: "ending-a-namespace-is-reached-from-and-2"
  msg: "ending a namespace is reached from ${namespace-system}, and you are standing in ${standing}"
}

control {
  name: "nuking-is-reached-from"
  msg: "nuking ${namespace-default} is reached from ${namespace-system}"
}

control {
  name: "you-are-standing-in-step-somewhere-else"
  msg: "you are standing in ${standing}; step somewhere else first"
}

control {
  name: "namespaces-exist-only-on-the-parquet-backend"
  msg: "namespaces exist only on the parquet backend, and this node keeps every attestation in one namespace"
}

control {
  name: "namespaces-exist-only-on-the-parquet-backend-2"
  msg: "namespaces exist only on the parquet backend; this node runs the ${store} backend, which keeps every attestation in one namespace"
}
