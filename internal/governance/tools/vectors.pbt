control {
  name: "vectors-index"
  msg: "The index, one per model: its vectors all have the model's dimensions."
}

control {
  name: "vectors"
  msg: "Vector search, a service a plugin provides (ADR-016): indexes of vectors, each found by its nearest."
}

control {
  name: "vectors-create-index"
  msg: "Make an index for vectors of a number of dimensions. An index that is there already with those dimensions is no error."
}

control {
  name: "vectors-create-index-dimensions"
  msg: "How many numbers each vector in it holds."
}

control {
  name: "vectors-add"
  msg: "Put vectors into an index, each under its id. An id added again is replaced, not doubled."
}

control {
  name: "vectors-add-vectors"
  msg: "The vectors, each an object with its id, its vector, a list of numbers, and the revision kept beside it, a number holds answers back."
}

control {
  name: "vectors-delete"
  msg: "Take vectors out of an index by their ids. An id the index does not hold is no error."
}

control {
  name: "vectors-delete-ids"
  msg: "The ids of the vectors to take out."
}

control {
  name: "vectors-holds"
  msg: "Which of some ids an index holds, each with the revision it was added with. An index that is not there holds none."
}

control {
  name: "vectors-holds-ids"
  msg: "The ids asked about."
}

control {
  name: "vectors-search"
  msg: "The vectors of an index nearest to one vector, nearest first, each by its id and its distance."
}

control {
  name: "vectors-search-vector"
  msg: "The vector to search from, a list of numbers."
}

control {
  name: "vectors-search-top-k"
  msg: "How many of the nearest to answer."
}
