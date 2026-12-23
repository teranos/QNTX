control {
  name: "ix-otel-takes-and-and-is-no"
  msg: "ix/otel takes ${ix-otel-traces} and ${ix-otel-metrics}, and ${path} is no signal it takes"
}

control {
  name: "an-otlp-http-export-is-a-post"
  msg: "an OTLP/HTTP export is a POST"
}

control {
  name: "ix-otel-reads-and-and-this-body"
  msg: "ix/otel reads ${otlp-protobuf} and ${otlp-json}, and this body is ${}"
}

control {
  name: "the-body-is-no"
  msg: "the body is no ${descriptor}: ${err}"
}
