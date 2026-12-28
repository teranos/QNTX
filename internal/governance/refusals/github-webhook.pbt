control {
  name: "the-apps-webhook-is-post"
  msg: "the App's webhook is POST"
}

control {
  name: "the-delivery-did-not-read"
  msg: "the delivery did not read: ${error}"
}

control {
  name: "the-delivery-is-not-signed-with-the"
  msg: "the delivery is not signed with the App's webhook secret"
}

control {
  name: "the-workflow-run-is-not-readable-json"
  msg: "the workflow_run is not readable JSON: ${error}"
}

control {
  name: "the-push-is-not-readable-json"
  msg: "the push is not readable JSON: ${error}"
}
