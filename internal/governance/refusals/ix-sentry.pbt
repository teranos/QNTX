control {
  name: "ix-sentry-takes-a-post"
  msg: "ix/sentry takes a POST"
}

control {
  name: "ix-sentry-takes-api-project-envelope-and"
  msg: "ix/sentry takes ${ix-sentry-prefix}api/<project>/envelope/ and ${ix-sentry-prefix}api/<project>/store/"
}

control {
  name: "ix-sentry-keeps-an-error-under-the"
  msg: "ix/sentry keeps an error under the DSN's key, of letters, digits, '-', '_' or '.', and at most ${sender-most} long; this request names ${sender}"
}

control {
  name: "an-event-of-is-not-json"
  msg: "an event of ${sender} is not JSON: ${error}"
}
