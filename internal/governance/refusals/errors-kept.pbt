control {
  name: "this-node-keeps-no-errors-it-has"
  msg: "this node keeps no errors: it has no database of its own"
}

control {
  name: "answers-get-and-delete-and-key-answers"
  msg: "${errors-path} answers GET and DELETE, ${errors-path}/{key} answers DELETE, and ${errors-path}/{id} answers GET with the error shown under that id"
}

control {
  name: "failed-to-read-errors-kept"
  msg: "failed to read errors_kept"
}

control {
  name: "failed-to-read-a-row-of-errors"
  msg: "failed to read a row of errors_kept"
}

control {
  name: "failed-to-read-every-row-of-errors"
  msg: "failed to read every row of errors_kept"
}

control {
  name: "failed-to-read-where-the-month-stands"
  msg: "failed to read where the month stands with Sentry"
}

control {
  name: "the-errors-were-not-deleted"
  msg: "the errors were not deleted"
}

control {
  name: "no-error-is-kept-under"
  msg: "no error is kept under ${key}"
}

control {
  name: "errors-are-kept-at"
  msg: "errors are kept at ${node}: read them on any node, and change what it keeps there"
}

control {
  name: "the-node-that-keeps-errors-did-not"
  msg: "the node that keeps errors, ${node}, did not answer"
}

control {
  name: "a-peer-reads-errors-and-the-day"
  msg: "a peer reads the errors and Sentry's day here, and ${path} is neither"
}

control {
  name: "only-a-node-asks-for-errors"
  msg: "only a node asks for the errors kept here"
}

control {
  name: "the-errors-passed-on-were-not-written"
  msg: "the errors passed on were not written"
}
