control {
  name: "a-file-is-named-by-the-id"
  msg: "a file is named by the id /api/files gave it, and ${id} is a path"
}

control {
  name: "this-node-holds-no-file-to-hand"
  msg: "this node holds no file ${id} to hand ${called}"
}

control {
  name: "the-screenshot-was-not-put-where-reads"
  msg: "the screenshot was not put where ${called} reads it: ${error}"
}
