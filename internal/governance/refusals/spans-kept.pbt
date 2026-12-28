control {
  name: "this-node-keeps-no-spans-it-has"
  msg: "this node keeps no spans: it has no database of its own"
}

control {
  name: "answers-get-and-delete"
  msg: "${spans-path} answers GET and DELETE"
}

control {
  name: "failed-to-read-spans-kept"
  msg: "failed to read spans_kept"
}

control {
  name: "failed-to-read-a-row-of-spans"
  msg: "failed to read a row of spans_kept"
}

control {
  name: "failed-to-read-every-row-of-spans"
  msg: "failed to read every row of spans_kept"
}

control {
  name: "failed-to-delete-from-spans-kept"
  msg: "failed to delete from spans_kept"
}

control {
  name: "failed-to-count-what-was-deleted-from"
  msg: "failed to count what was deleted from spans_kept"
}
