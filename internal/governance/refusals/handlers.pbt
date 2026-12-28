control {
  name: "the-user-store-did-not-answer"
  msg: "the User store did not answer"
}

control {
  name: "no-registration-ceremony"
  msg: "no registration ceremony"
}

control {
  name: "the-attestation-did-not-parse"
  msg: "the attestation did not parse"
}

control {
  name: "the-attestation-did-not-validate"
  msg: "the attestation did not validate"
}

control {
  name: "the-credential-id-is-longer-than-1023"
  msg: "the credential id is longer than 1023 bytes"
}

control {
  name: "the-public-key-is-longer-than-4096"
  msg: "the public key is longer than 4096 bytes"
}

control {
  name: "user-identity-proof-rejected"
  msg: "user identity proof rejected"
}

control {
  name: "no-owner-key-was-proven"
  msg: "no owner key was proven"
}

control {
  name: "no-admission"
  msg: "no admission"
}

control {
  name: "is-not-listed"
  msg: "${admitted-as} is not listed"
}

control {
  name: "the-admission-no-longer-holds"
  msg: "the admission no longer holds"
}

control {
  name: "the-passkey-was-made-for"
  msg: "the passkey was made for ${user-id}"
}

control {
  name: "the-credential-was-not-written"
  msg: "the credential was not written"
}

control {
  name: "the-session-was-not-created"
  msg: "the session was not created"
}

control {
  name: "no-half-admission"
  msg: "no half-admission"
}

control {
  name: "no-login-ceremony"
  msg: "no login ceremony"
}

control {
  name: "the-passkeys-counter-did-not-advance"
  msg: "the passkey's counter did not advance"
}

control {
  name: "the-device-was-not-recorded"
  msg: "the device was not recorded"
}

control {
  name: "query-parameter-q-is-required"
  msg: "Query parameter 'q' is required"
}

control {
  name: "failed-to-generate-query-embedding"
  msg: "Failed to generate query embedding"
}

control {
  name: "failed-to-serialize-embedding"
  msg: "Failed to serialize embedding"
}

control {
  name: "failed-to-perform-search"
  msg: "Failed to perform search: ${error}"
}

control {
  name: "invalid-request-body-2"
  msg: "Invalid request body"
}

control {
  name: "attestationids-field-is-required"
  msg: "AttestationIDs field is required"
}

control {
  name: "failed-to-get-model-info"
  msg: "Failed to get model info"
}

control {
  name: "source-ids-field-is-required"
  msg: "source_ids field is required"
}

control {
  name: "maximum-500-source-ids-per-request"
  msg: "Maximum 500 source_ids per request"
}

control {
  name: "failed-to-retrieve-embeddings"
  msg: "Failed to retrieve embeddings"
}

control {
  name: "failed-to-query-unembedded-attestations"
  msg: "Failed to query unembedded attestations"
}

control {
  name: "failed-to-read-the-unembedded-attestations"
  msg: "Failed to read the unembedded attestations"
}

control {
  name: "failed-to-retrieve-projection-methods"
  msg: "Failed to retrieve projection methods"
}

control {
  name: "failed-to-retrieve-projections-for"
  msg: "Failed to retrieve projections for ${method}"
}

control {
  name: "nothing-answers-on-this-node-its-web"
  msg: "nothing answers ${path} on this node; its web is served beside it"
}

control {
  name: "plugin-is-not-enabled-enable-it-in"
  msg: "Plugin ${name} is not enabled: enable it in the plugin element"
}

control {
  name: "the-plugin-is-stopped-and"
  msg: "the plugin is stopped, and ${error}"
}

control {
  name: "unknown-action-expected-pause-resume-restart-enable"
  msg: "Unknown action: ${action} (expected 'pause', 'resume', 'restart', 'enable', 'disable' or 'archive')"
}

control {
  name: "no-such-item"
  msg: "no such item"
}

control {
  name: "no-such-item-2"
  msg: "no such item: ${name}"
}
