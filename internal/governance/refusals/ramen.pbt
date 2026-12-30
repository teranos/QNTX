control {
  name: "is-no-kind-of-work"
  msg: "${kind} is no kind of work: a kind is a-z, 0-9 and '-', ${most} at the most"
}

control {
  name: "is-no-items-name"
  msg: "${name} is no item's name: a-z, 0-9, '-', '_' and '.', no dot first, ${most} at the most"
}

control {
  name: "is-not-an-item-on-one-line"
  msg: "the item is not one line of ${most} bytes at the most: it is ${bytes} bytes over ${lines} lines"
}

control {
  name: "stands-in-the-backlog-already"
  msg: "${key} stands in etcd already, and what stands is not placed again"
}
