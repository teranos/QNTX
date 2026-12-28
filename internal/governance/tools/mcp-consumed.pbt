control {
  name: "mcp-consumed-name"
  msg: "What the node calls the server, e.g. linear."
}

control {
  name: "mcp"
  msg: "The MCP servers of other systems the node consumes: ROOT's alone, connected by whoever stands at ROOT, the node's agents included, with a person at ROOT saying yes at the server when it asks for one, the grant kept sealed and never answered back, and served to the node's agents as MCP servers of their own, through the node."
}

control {
  name: "mcp-list"
  msg: "The MCP servers the node consumes: each one's name, URL, who connected it and when. A grant is never answered."
}

control {
  name: "mcp-list-name"
  msg: "What the node calls the server."
}

control {
  name: "mcp-list-url"
  msg: "Where the server answers."
}

control {
  name: "mcp-list-by"
  msg: "Who connected it, or whose call last refreshed its token."
}

control {
  name: "mcp-list-at"
  msg: "When, as RFC 3339."
}

control {
  name: "mcp-connect"
  msg: "Connects the node to an MCP server at a URL. A server that asks for authorization answers with where to say yes; once the yes comes back, the grant is kept sealed under the name. A server that asks for none answers with its tools."
}

control {
  name: "mcp-connect-url"
  msg: "Where the server answers, over https."
}

control {
  name: "mcp-connect-name"
  msg: "What the node calls the server."
}

control {
  name: "mcp-connect-url-2"
  msg: "Where the server answers."
}

control {
  name: "mcp-connect-authorize"
  msg: "Where a person at ROOT says yes, in a browser logged in here. An agent hands it to them. Empty when the server asked for none."
}

control {
  name: "mcp-connect-tools"
  msg: "The names of the server's tools, when it answered without a yes. Empty while a yes is waited on."
}

control {
  name: "mcp-tools"
  msg: "The tools an MCP server the node consumes lists, asked of it on the grant kept for it. A token that expired is refreshed, and what the refresh issued is kept."
}

control {
  name: "mcp-tools-name"
  msg: "The tool's name, as the server lists it."
}

control {
  name: "mcp-tools-description"
  msg: "What the server says the tool does."
}

control {
  name: "mcp-drop"
  msg: "Drops an MCP server the node consumes, and the grant kept for it."
}

control {
  name: "mcp-drop-name"
  msg: "What the node calls the server."
}

control {
  name: "mcp-drop-url"
  msg: "Where the server answers."
}

control {
  name: "mcp-drop-by"
  msg: "Who connected it, or whose call last refreshed its token."
}

control {
  name: "mcp-drop-at"
  msg: "When, as RFC 3339."
}
