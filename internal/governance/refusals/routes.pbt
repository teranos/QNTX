control {
  name: "takes-at-most-bytes"
  msg: "${path} takes at most ${plugin-path-body} bytes"
}

control {
  name: "the-body-of-did-not-read"
  msg: "the body of ${path} did not read: ${err}"
}
