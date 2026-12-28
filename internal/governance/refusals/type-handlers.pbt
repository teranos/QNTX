control {
  name: "failed-to-query-type-attestations"
  msg: "failed to query type attestations"
}

control {
  name: "failed-to-fetch-type-attestation"
  msg: "failed to fetch type attestation ${type-name}"
}

control {
  name: "type-not-found"
  msg: "Type ${type-name} not found"
}

control {
  name: "type-name-is-required"
  msg: "Type name is required"
}

control {
  name: "invalid-type-name"
  msg: "Invalid type name '${name}': ${err}"
}

control {
  name: "too-many-fields-maximum-50-fields-allowed"
  msg: "Too many fields: ${total-fields}. Maximum 50 fields allowed per type"
}

control {
  name: "invalid-rich-string-field"
  msg: "Invalid rich_string_field '${field-name}': ${err}"
}

control {
  name: "invalid-array-field"
  msg: "Invalid array_field '${field-name}': ${err}"
}

control {
  name: "invalid"
  msg: "Invalid ${key} '${name}': ${err}"
}

control {
  name: "start-field-and-end-field-a-type"
  msg: "start_field ${start-field} and end_field ${end-field}: a type names where its attestations start and end, both or neither"
}

control {
  name: "failed-to-create-type-attestation-for"
  msg: "Failed to create type attestation for '${name}': ${err}"
}
