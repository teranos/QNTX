control {
  name: "the-body-is-larger-than-256-kib"
  msg: "the body is larger than 256 KiB"
}

control {
  name: "no-label"
  msg: "no label"
}

control {
  name: "a-token-is-already-named"
  msg: "a token is already named ${label}: ${id}"
}

control {
  name: "auth-grants-in-am-toml-already-names"
  msg: "auth.grants in am.toml already names ${label}"
}

control {
  name: "a-token-is-minted-for-a-third"
  msg: "a token is minted for a third-party client, as ${level-oauth}, and this named ${said}"
}

control {
  name: "roots-client-is-roots-to-mint"
  msg: "ROOT's client is ROOT's to mint"
}

control {
  name: "roots-client-answers-at-mcp-the-nodes"
  msg: "ROOT's client answers at /mcp, the node's, and this named ${namespaces} namespaces"
}

control {
  name: "a-client-acts-in-one-namespace-picked"
  msg: "a client acts in one namespace, picked at minting, and this named ${namespaces}"
}

control {
  name: "a-client-has-a-return-address-and"
  msg: "a client has a return address, and this named none"
}

control {
  name: "the-token-was-not-written"
  msg: "the token was not written"
}

control {
  name: "malformed-path"
  msg: "malformed path"
}

control {
  name: "no-id"
  msg: "no id"
}

control {
  name: "the-node-does-not-list-token"
  msg: "the node does not list token ${id}"
}

control {
  name: "this-nodes-token-store-cannot-change-where"
  msg: "this node's token store cannot change where a token is"
}

control {
  name: "no-namespace-was-named"
  msg: "no namespace was named"
}

control {
  name: "only-a-client-is-put-into-namespaces"
  msg: "only a client is put into namespaces, and ${id} is a ${level} token"
}

control {
  name: "instructions-are-at-most-characters-and-these"
  msg: "instructions are at most ${max-instructions-runes} characters, and these are ${n}"
}

control {
  name: "this-nodes-token-store-cannot-change-a"
  msg: "this node's token store cannot change a token's instructions"
}

control {
  name: "only-a-client-has-instructions-and-is"
  msg: "only a client has instructions, and ${id} is a ${level} token"
}
