control {
  name: "not-an-element-path"
  msg: "not an element path: ${path}"
}

control {
  name: "failed-to-resolve-the-namespace-this-readers"
  msg: "failed to resolve the namespace this reader's elements come from"
}

control {
  name: "failed-to-list-published-element-modules"
  msg: "failed to list published element modules"
}

control {
  name: "an-element-module-is-asked-for-as"
  msg: "an element module is asked for as /g/{name}.js, got ${rest}"
}

control {
  name: "failed-to-read-the-element-module-published"
  msg: "failed to read the element module published as ${subject}"
}

control {
  name: "no-module-published-for-with-predicate"
  msg: "no module published for ${subject} with predicate ${element-module-predicate}"
}

control {
  name: "the-module-published-as-carries-no"
  msg: "the module published as ${subject} carries no ${element-source-attribute}"
}
