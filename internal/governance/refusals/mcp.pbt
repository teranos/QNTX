control {
  name: "a-connector-acts-in-one-namespace-and"
  msg: "a connector acts in one namespace, and this one names ${namespaces}"
}

control {
  name: "a-connector-answers-at-a-signums-mcp"
  msg: "a connector answers at a signum's MCP server, /mcp/ and the signum's name, and this names none: the node's MCP server is no connector's"
}

control {
  name: "mcp-serves-a-signum-to-a-connector-and"
  msg: "/mcp/${named} serves the signum ${named} to a connector, and this caller is none: the node's MCP server is /mcp"
}

control {
  name: "the-mcp-request-body-did-not-read"
  msg: "the MCP request body did not read: ${error}"
}

control {
  name: "the-mcp-request-body-is-more-than"
  msg: "the MCP request body is more than the ${most} bytes ${path} takes"
}

control {
  name: "the-arguments-to-did-not-read"
  msg: "the arguments to ${sigil} did not read: ${err}"
}

control {
  name: "the-node-is-not-serving-so-cannot"
  msg: "the node is not serving, so ${sigil} cannot be asked"
}

control {
  name: "the-arguments-to-did-not-read-2"
  msg: "the arguments to ${path} did not read: ${err}"
}

control {
  name: "the-arguments-to-do-not-marshal"
  msg: "the arguments to ${tool} do not marshal: ${err}"
}

control {
  name: "arguments-does-not-take-what-was-sent"
  msg: "${invalid} (arguments): ${tool} does not take what was sent: ${err}"
}

control {
  name: "calls-on-this-nodes-http-api-no"
  msg: "Calls ${route} on this node's HTTP API. No sigil answers it yet, so what it takes and answers is not stated."
}

control {
  name: "is-not-a-path-answers"
  msg: "${path} is not a path ${method} ${path2} answers"
}

control {
  name: "could-not-be-asked-2"
  msg: "${method} ${target} could not be asked: ${err}"
}

control {
  name: "answered-2"
  msg: "${method} ${target} answered ${status}: ${said}"
}
