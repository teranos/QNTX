control {
  name: "carries-no-message-so-none-of-its"
  msg: "${signum} ${named} carries no message, so none of its fields can follow a column"
}

control {
  name: "holds-no-sigil-it-holds"
  msg: "${signum} holds no sigil ${named}; it holds ${names}"
}

control {
  name: "follows-nothing"
  msg: "${signum} follows nothing"
}

control {
  name: "does-not-follow-it-follows"
  msg: "${signum} does not follow ${reference}; it follows ${names}"
}

control {
  name: "follows-and-the-schema-has-none-of"
  msg: "${signum} follows ${reference}, and the schema has none of its columns"
}

control {
  name: "follows-and-is-no-message"
  msg: "${signum} follows ${field}, and ${message} is no message"
}

control {
  name: "follows-and-has-no-field"
  msg: "${signum} follows ${field}, and ${message} has no field ${field2}"
}

control {
  name: "carries-which-is-no-message"
  msg: "${signum} ${named} carries ${message}, which is no message"
}
