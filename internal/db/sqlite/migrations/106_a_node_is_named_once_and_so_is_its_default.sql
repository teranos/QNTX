-- What the node and its default namespace are called, beside its key (ADR-061, ADR-026).
ALTER TABLE node_identity ADD COLUMN name TEXT;
ALTER TABLE node_identity ADD COLUMN default_namespace TEXT;
