// Package embeddings provides HTTP handlers for the QNTX embedding service:
// semantic search, vector generation, HDBSCAN clustering, UMAP projection.
//
// Embedding inference and clustering are served by an external plugin via gRPC.
package embeddings

import (
	"context"
	"database/sql"
	"net/http"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/ats/types"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

// Service defines the embedding operations used by handlers.
// Matches the interface already defined on QNTXServer.embeddingService.
type Service interface {
	GenerateEmbedding(text, model string) (*EmbeddingResult, error)
	GenerateBatchEmbeddings(texts []string, model string) (*BatchEmbeddingResult, error)
	GetModelInfo(model string) (*ModelInfo, error)
	SerializeEmbedding(embedding []float32) ([]byte, error)
	DeserializeEmbedding(data []byte) ([]float32, error)
	ComputeSimilarity(a, b []float32) (float32, error)
	Close() error
}

// EmbeddingServiceForClustering is the subset of the embedding service needed for clustering and projection.
type EmbeddingServiceForClustering interface {
	DeserializeEmbedding(data []byte) ([]float32, error)
	SerializeEmbedding(embedding []float32) ([]byte, error)
}

// ClusterFunc runs HDBSCAN clustering on a flat array of embeddings.
// Plugin path passes PluginEmbeddingService.ClusterHDBSCAN.
type ClusterFunc func(data []float32, nPoints, dims, minClusterSize int) (*ClusterResult, error)

// ReduceFunc calls the reduce plugin via gRPC for projection operations.
type ReduceFunc func(ctx context.Context, method, path string, body []byte) ([]byte, error)

// Handler handles HTTP requests for the embedding service.
type Handler struct {
	DB       *sql.DB
	ReadDB   *sql.DB // read-only connection, no write lock contention
	Store    *storage.EmbeddingStore
	Service  Service
	ATSStore ats.AttestationStore
	// "a namespace remembers by meaning, in Qdrant."
	// 「[Fable 5.2] In is the embeddings and attestations of the namespace a request is」
	// 「[Fable 5.2] asked in. Nil is a node with one namespace: Store and ATSStore.」
	In          func(r *http.Request) (*storage.EmbeddingStore, ats.AttestationStore, error)
	Logger      *zap.SugaredLogger
	CallReduce  ReduceFunc  // optional: for projection via reduce plugin
	ClusterFunc ClusterFunc // required: clustering via plugin gRPC
	Invalidator func()      // cluster cache invalidation callback
}

// readDB returns ReadDB if set, otherwise falls back to DB.
func (h *Handler) readDB() *sql.DB {
	if h.ReadDB != nil {
		return h.ReadDB
	}
	return h.DB
}

// 「[Fable 5.2] in is the embeddings and attestations a request reads: those of the」
// 「[Fable 5.2] namespace it is asked in.」
func (h *Handler) in(r *http.Request) (*storage.EmbeddingStore, ats.AttestationStore, error) {
	if h.In == nil {
		return h.Store, h.ATSStore, nil
	}
	return h.In(r)
}

// getAttestationByID retrieves a single attestation through the attestation store.
// Falls back to Go's *sql.DB if the store doesn't support direct get.
func (h *Handler) getAttestationByID(id string) (*types.As, error) {
	return h.AttestationIn(h.ATSStore, id)
}

// 「[Fable 5.2] AttestationIn retrieves a single attestation from the store given.」
func (h *Handler) AttestationIn(held ats.AttestationStore, id string) (*types.As, error) {
	type singleGetter interface {
		GetAttestation(id string) (*types.As, error)
	}
	if sg, ok := held.(singleGetter); ok {
		as, err := sg.GetAttestation(id)
		if err != nil {
			return nil, err
		}
		// The store's nil answer and the SQL path's miss are one contract:
		// errors.Is(err, storage.ErrNotFound), never a nil to forget to check.
		if as == nil {
			return nil, errors.Wrapf(storage.ErrNotFound, "attestation %s", id)
		}
		return as, nil
	}
	return storage.GetAttestationByID(h.DB, id)
}
