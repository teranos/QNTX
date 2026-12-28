control {
  name: "the-mcp-servers-the-node-consumes-are"
  msg: "the MCP servers the node consumes are asked for through the gate, and this asking came through none"
}

control {
  name: "the-mcp-servers-the-node-consumes-are-2"
  msg: "the MCP servers the node consumes are ROOT's"
}

control {
  name: "the-nodes-agents-are-given-the-server"
  msg: "the node's agents are given the server under its name, so it is lowercase letters, digits and _, and not ${node-agent-mcp}, the node's own"
}

control {
  name: "this-node-serves-no-auth-so-no"
  msg: "this node serves no auth, so no authorization can come back to it"
}

control {
  name: "neither-asked-for-a-yes-nor-answered"
  msg: "${at} neither asked for a yes nor answered within ${consumed-wait}"
}

control {
  name: "url-is-where-the-mcp-server-answers"
  msg: "url is where the MCP server answers, and ${raw} is no URL with a host"
}

control {
  name: "the-node-reaches-an-mcp-server-over"
  msg: "the node reaches an MCP server over https, and ${at} is ${scheme}"
}

control {
  name: "this-node-serves-no-auth-so-no-2"
  msg: "this node serves no auth, so no yes comes back to it"
}

control {
  name: "a-yes-is-posted-as-json-state"
  msg: "a yes is posted as JSON: state, code, iss, error, error_description"
}

control {
  name: "this-yes-is-unknown-already-finished-or"
  msg: "this yes is unknown, already finished, or older than ten minutes"
}

control {
  name: "the-mcp-request-body-is-more-than-2"
  msg: "the MCP request body is more than the ${node-body-most} bytes ${path} takes"
}
