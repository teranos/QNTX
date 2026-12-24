control {
  name: "opted-into-no-codex-agent-set-one"
  msg: "${namespace} opted into no Codex agent: set one with agents set, harness codex"
}

control {
  name: "codex-sandbox-must-be-explicitly-read-only"
  msg: "Codex sandbox must be explicitly read-only or workspace-write, got ${sandbox}"
}
