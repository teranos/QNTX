control {
  name: "invalid-plugin-route"
  msg: "Invalid plugin route"
}

control {
  name: "plugin-is-still-loading-please-retry"
  msg: "Plugin '${plugin-name}' is still loading, please retry"
}

control {
  name: "plugin-routing-state-is-corrupt"
  msg: "Plugin '${plugin-name}' routing state is corrupt"
}

control {
  name: "plugin-initialization-failed"
  msg: "Plugin '${plugin-name}' initialization failed: ${init-err}"
}

control {
  name: "plugin-mux-not-found-after-initialization"
  msg: "Plugin '${plugin-name}' mux not found after initialization"
}

control {
  name: "failed-to-read-request-body"
  msg: "Failed to read request body: ${err}"
}

control {
  name: "plugin-is-still-loading"
  msg: "Plugin '${plugin-name}' is still loading"
}

control {
  name: "plugin-not-found"
  msg: "Plugin '${plugin-name}' not found"
}

control {
  name: "plugin-websocket-error"
  msg: "Plugin '${plugin-name}' WebSocket error: ${err}"
}

control {
  name: "plugin-has-no-websocket-handler-at-ws"
  msg: "Plugin '${plugin-name}' has no WebSocket handler at /ws/${plugin-name}"
}
