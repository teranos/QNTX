control {
  name: "method-not-allowed-2"
  msg: "Method not allowed"
}

control {
  name: "this-route-was-served-without-a-gate"
  msg: "this route was served without a gate"
}

control {
  name: "failed-to-query-attestations"
  msg: "failed to query attestations"
}

control {
  name: "invalid-limit"
  msg: "invalid limit: ${v}"
}

control {
  name: "on-names-a-single-day-and-cannot"
  msg: "on=${on} names a single day and cannot combine with since/until"
}

control {
  name: "invalid-on-expression"
  msg: "invalid on expression ${on}: ${err}"
}

control {
  name: "invalid-since-expression"
  msg: "invalid since expression ${since}: ${err}"
}

control {
  name: "invalid-until-expression"
  msg: "invalid until expression ${until}: ${err}"
}

control {
  name: "invalid-request-body"
  msg: "Invalid request body: ${err}"
}

control {
  name: "is-signed-by-and-this-request-is"
  msg: "${id} is signed by ${signer-did}, and this request is admitted as no person who could hold it"
}

control {
  name: "the-user-who-signed-was-not-read"
  msg: "the User ${user-id} who signed ${id} was not read"
}

control {
  name: "is-signed-by-and-is-admitted-as"
  msg: "${id} is signed by ${signer-did}, and ${identity} is admitted as no User this node keeps"
}

control {
  name: "is-signed-by-a-key-user-does"
  msg: "${id} is signed by ${signer-did}, a key User ${id2} does not hold"
}

control {
  name: "a-runtime-line-opens-only-a-plugins"
  msg: "${outside}: a runtime line opens only a plugin's route the compiled table does not name to a level"
}

control {
  name: "a-line-names-the-words-as-predicates"
  msg: "a ${subject} line names the words as predicates and the roles as contexts"
}

control {
  name: "is-roots-to-write-and-this-node"
  msg: "${granting} is ROOT's to write, and this node has no login"
}

control {
  name: "is-roots-to-write-and-this-request"
  msg: "${granting} is ROOT's to write, and this request carries no admission"
}

control {
  name: "is-roots-to-write-and-this-admission"
  msg: "${granting} is ROOT's to write, and this admission is ${level-name}"
}

control {
  name: "of-in-is-not-this-admissions-to"
  msg: "${granting} of ${predicates} in ${contexts} is not this admission's to write: it is ${level-name} holding ${roles}"
}

control {
  name: "holding-may-not-write"
  msg: "${level-name} holding ${roles} may not write ${predicate}"
}

control {
  name: "is-signed-by-naming-actors-and-this"
  msg: "${id} is signed by ${signer-did} naming actors ${actors}, and this node writes it as ${actors2}: the signer names them so"
}

control {
  name: "an-attestation-signed-by-names-its-id"
  msg: "an attestation signed by ${signer-did} names its id: the node generates none under a signature"
}

control {
  name: "an-id-is-seeded-from-the-first"
  msg: "an id is seeded from the first subject and predicate, and the attestation names subjects ${subjects} and predicates ${predicates}"
}

control {
  name: "failed-to-generate-asid-for-subjects"
  msg: "failed to generate ASID for subjects ${subjects}"
}

control {
  name: "is-signed-by-and-names-no-timestamp"
  msg: "${id} is signed by ${signer-did} and names no timestamp: the node sets none under a signature"
}

control {
  name: "signature-not-verified"
  msg: "signature not verified"
}

control {
  name: "failed-to-create-attestation-subjects-predicates-source"
  msg: "failed to create attestation ${id} (subjects: ${subjects}, predicates: ${predicates}, source: ${source})"
}

control {
  name: "a-ucan-says-the-whole-line"
  msg: "a UCAN says the whole line, so nothing is named beside it"
}

control {
  name: "a-ucan-is-brought-as-one"
  msg: "the source ucan is of a line that came as a UCAN: send the UCAN itself, as ucan"
}

control {
  name: "a-ucan-is-brought-by-nobody"
  msg: "a UCAN is brought by somebody this node let in, and this request names nobody"
}

control {
  name: "a-ucan-was-not-taken"
  msg: "the UCAN was not taken: ${err}"
}

control {
  name: "a-ucan-has-ended"
  msg: "${id} has ended"
}

control {
  name: "a-ucan-grants-no-role"
  msg: "${id} says ${what}: who holds a role, and what a role reaches and says, is not carried in by a UCAN"
}

control {
  name: "a-ucan-was-not-read-back"
  msg: "whether ${id} is kept, and holds, was not read"
}

control {
  name: "a-ucan-id-is-taken"
  msg: "${id} is the id of another line here, so this one is not kept"
}
