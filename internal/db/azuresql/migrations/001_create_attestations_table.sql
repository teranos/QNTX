-- Attestations for the Azure SQL backend. The multi-value fields are JSON
-- arrays, and attributes the JSON text as written, so a signature over it still
-- holds. An id is compared byte for byte: a database's own collation takes AS-a
-- and AS-A for one.
CREATE TABLE {schema}.attestations (
    id NVARCHAR(256) COLLATE Latin1_General_100_BIN2 NOT NULL PRIMARY KEY,
    subjects NVARCHAR(MAX) NOT NULL,
    predicates NVARCHAR(MAX) NOT NULL,
    contexts NVARCHAR(MAX) NOT NULL,
    actors NVARCHAR(MAX) NOT NULL,
    timestamp BIGINT NOT NULL,
    source NVARCHAR(MAX) NOT NULL,
    attributes NVARCHAR(MAX) NOT NULL,
    created_at BIGINT NOT NULL,
    signature VARBINARY(MAX),
    signer_did NVARCHAR(MAX),
    INDEX idx_attestations_timestamp (timestamp)
);
