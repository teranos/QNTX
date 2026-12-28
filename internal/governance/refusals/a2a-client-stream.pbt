control {
  name: "the-pinned-a2aservice-has-no"
  msg: "the pinned A2AService has no ${rpc}"
}

control {
  name: "takes-a-json-object-and-what-was"
  msg: "${rpc} takes a JSON object, and what was sent is not one: ${error}"
}

control {
  name: "is-asked-with-get-or-post"
  msg: "${rpc} is asked with GET or POST"
}

control {
  name: "streaming-not-supported"
  msg: "streaming not supported"
}

control {
  name: "streamed-what-is-no-lf-a2a-v1"
  msg: "${agent} streamed what is no lf.a2a.v1.StreamResponse: ${error}"
}
