control {
  name: "ramen"
  msg: "Work placed in the cluster's etcd for a machine's ramen: the mycelia of a machine that carries work takes an item out and puts it in its ramen's backlog, and ramen performs it."
}

control {
  name: "ramen-place"
  msg: "Places an item of a kind in the cluster's etcd, at ${prefix}<kind>/<name>, where it waits ${stays} for a machine that carries work. A name that stands there is not placed again."
}

control {
  name: "ramen-place-kind"
  msg: "The kind of work, as mycelia and ramen name one: a-z, 0-9 and '-'."
}

control {
  name: "ramen-place-name"
  msg: "The item's name, a file's in ramen's backlog: a-z, 0-9, '-', '_' and '.', and no dot first."
}

control {
  name: "ramen-place-item"
  msg: "The item, on one line of ${most} bytes at the most: what ramen's act of that kind is given."
}

control {
  name: "ramen-place-key"
  msg: "The key in etcd the item waits at."
}

control {
  name: "ramen-place-stays"
  msg: "How long it waits there before etcd lets it go."
}
