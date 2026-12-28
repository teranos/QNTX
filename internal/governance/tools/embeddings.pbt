control {
  name: "embeddings-model"
  msg: "The model, by name; none is the embedding provider's first."
}

control {
  name: "embeddings-cluster-id"
  msg: "The cluster, by its id."
}

control {
  name: "embeddings-limit"
  msg: "How many to answer at most."
}

control {
  name: "embeddings-generate"
  msg: "Text as a vector, by a model."
}

control {
  name: "generate-text"
  msg: "The text to embed."
}

control {
  name: "embeddings-generate-batch"
  msg: "Texts as vectors, by a model, in the order they were sent."
}

control {
  name: "generate-batch-texts"
  msg: "The texts to embed, a list."
}

control {
  name: "embeddings-batch"
  msg: "Embed attestations by their ids and keep what was embedded, with how many were and were not."
}

control {
  name: "batch-attestation-ids"
  msg: "The attestations to embed, by id."
}

control {
  name: "embeddings-cluster"
  msg: "Cluster every kept embedding of a model with HDBSCAN, matched against the clusters before so a cluster keeps its id."
}

control {
  name: "cluster-min-cluster-size"
  msg: "The fewest members a cluster holds."
}

control {
  name: "cluster-cluster-threshold"
  msg: "How similar a new embedding is to a centroid to be put in its cluster."
}

control {
  name: "cluster-cluster-match-threshold"
  msg: "How similar a cluster is to one before to keep its id."
}

control {
  name: "embeddings-clusters"
  msg: "The clusters that stand: each with its label, members, status and when it was first and last seen."
}

control {
  name: "embeddings-samples"
  msg: "Texts sampled from one cluster."
}

control {
  name: "samples-size"
  msg: "How many texts to sample."
}

control {
  name: "embeddings-members"
  msg: "The newest attestations in one cluster."
}

control {
  name: "embeddings-memberships"
  msg: "Which cluster each of some attestations is in."
}

control {
  name: "memberships-ids"
  msg: "The attestations, by id, separated by commas."
}

control {
  name: "embeddings-by-source"
  msg: "The kept embeddings of some attestations: each vector with its model and dimensions."
}

control {
  name: "by-source-source-ids"
  msg: "The attestations, by id."
}

control {
  name: "embeddings-timeline"
  msg: "How the clusters changed, run by run."
}

control {
  name: "embeddings-info"
  msg: "Whether embedding is served, by which models, how much is embedded and how far behind it is."
}

control {
  name: "embeddings-unembedded"
  msg: "Attestations with text that nothing has embedded yet, by id."
}

control {
  name: "embeddings-project"
  msg: "Project every kept embedding of a model into two dimensions, by each method the node is set to."
}

control {
  name: "project-n-neighbors"
  msg: "UMAP's neighbours."
}

control {
  name: "project-min-dist"
  msg: "UMAP's least distance."
}

control {
  name: "project-perplexity"
  msg: "t-SNE's perplexity."
}

control {
  name: "embeddings-projections"
  msg: "The kept embeddings in two dimensions, by method, with their clusters."
}

control {
  name: "embeddings"
  msg: "Embedding, a service a plugin provides (ADR-017), and what the node keeps of what it embedded, clustered and projected."
}

control {
  name: "search"
  msg: "Attestations found by what their text means: the query embedded, its nearest kept embeddings found by vector search."
}

control {
  name: "search-semantic"
  msg: "The attestations whose text is nearest in meaning to a query, as similar as a threshold or more, within the caller's read scope."
}

control {
  name: "search-semantic-q"
  msg: "What to search for, in words."
}

control {
  name: "search-semantic-limit"
  msg: "How many to answer at most; 10 when none."
}

control {
  name: "search-semantic-threshold"
  msg: "The least similarity, from 0 to 1; 0.7 when none."
}

control {
  name: "search-semantic-cluster-id"
  msg: "Only within this cluster, by its id."
}
