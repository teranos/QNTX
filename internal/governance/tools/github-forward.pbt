control {
  name: "github-forward-forward"
  msg: "Set a node this node hands the App's webhook deliveries to, untouched, once it has verified them. The far node verifies them too, so it holds this node's webhook secret. Turned off, nothing goes there."
}

control {
  name: "forward-url"
  msg: "The far node's webhook URL."
}

control {
  name: "forward-enabled"
  msg: "true or false."
}

control {
  name: "forward-forward"
  msg: "The forward as it now stands."
}
