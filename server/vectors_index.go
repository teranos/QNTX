package server

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/internal/slug"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/plugin/grpc/services"
	errors "github.com/teranos/sacred-error"
)

// 「[Fable 5.2] routedIndex is where the embedding store of one namespace keeps and finds」
// 「[Fable 5.2] its vectors: vector search, a service a plugin provides (ADR-016), through」
// 「[Fable 5.2] the router the provider registered with. One index per namespace and model」
// 「[Fable 5.2] (ADR-026, ADR-019), made the first time a vector of that model is kept.」
type routedIndex struct {
	s *QNTXServer
	// "a namespace remembers by meaning, in Qdrant."
	// 「[Fable 5.2] namespace is the one whose vectors these are; its indexes are named for it.」
	namespace string
	made      sync.Map // made indexes, by provider generation and name
	// generation counts the providers registered: an index made for one is
	// not made for the next, even when a call to the first ends after.
	generation atomic.Uint64
	// router is the vector search router and its token; the node's own when
	// nil.
	router func() (*services.VectorSearchServer, string, *protocol.Refusal)
}

// vectorRouter is the router this index reaches vector search through.
func (r *routedIndex) vectorRouter() (*services.VectorSearchServer, string, *protocol.Refusal) {
	if r.router != nil {
		return r.router()
	}
	return r.s.vectorRouter()
}

// providerChanged forgets which indexes were made: a provider that registers
// may hold none of them, and is asked to make each again.
func (r *routedIndex) providerChanged() {
	r.generation.Add(1)
	r.made.Clear()
}

// madeKey is an index as made for the provider of one generation.
type madeKey struct {
	generation uint64
	index      string
}

// indexCallTimeout bounds one call to the vector search provider.
const indexCallTimeout = 30 * time.Second

// 「[Fable 5.2] embeddingsIndex is the index a namespace keeps a model's embeddings in,」
// 「[Fable 5.2] named by the namespace's slug so that no other namespace finds them there.」
func embeddingsIndex(namespace, model string) string {
	return "embeddings." + slug.Of(namespace) + "." + model
}

func (r *routedIndex) Keep(model string, dimensions int, id string, vector []float32) error {
	router, token, refused := r.vectorRouter()
	if refused != nil {
		return errors.New(refused.GetSays())
	}
	ctx, cancel := context.WithTimeout(context.Background(), indexCallTimeout)
	defer cancel()
	index := embeddingsIndex(r.namespace, model)
	made := madeKey{generation: r.generation.Load(), index: index}
	if _, done := r.made.Load(made); !done {
		if _, err := router.CreateIndex(ctx, &protocol.CreateIndexRequest{AuthToken: token, Name: index, Dimensions: int32(dimensions)}); err != nil {
			return errors.Wrapf(err, "the index %s of %d dimensions was not made", index, dimensions)
		}
		r.made.Store(made, true)
	}
	if _, err := router.AddVectors(ctx, &protocol.AddVectorsRequest{AuthToken: token, Index: index,
		Vectors: []*protocol.VectorEntry{{Id: id, Vector: vector}}}); err != nil {
		return errors.Wrapf(err, "%s was not added to %s", id, index)
	}
	return nil
}

func (r *routedIndex) Forget(model string, ids []string) error {
	router, token, refused := r.vectorRouter()
	if refused != nil {
		return errors.New(refused.GetSays())
	}
	ctx, cancel := context.WithTimeout(context.Background(), indexCallTimeout)
	defer cancel()
	if _, err := router.DeleteVectors(ctx, &protocol.DeleteVectorsRequest{AuthToken: token, Index: embeddingsIndex(r.namespace, model), Ids: ids}); err != nil {
		return errors.Wrapf(err, "%d vectors were not taken out of %s", len(ids), embeddingsIndex(r.namespace, model))
	}
	return nil
}

func (r *routedIndex) Nearest(model string, query []float32, limit int) ([]storage.VectorHit, error) {
	router, token, refused := r.vectorRouter()
	if refused != nil {
		return nil, errors.New(refused.GetSays())
	}
	ctx, cancel := context.WithTimeout(context.Background(), indexCallTimeout)
	defer cancel()
	if model == "" {
		embedding, token, refused := r.s.embeddingRouter()
		if refused != nil {
			return nil, errors.New(refused.GetSays())
		}
		info, err := embedding.ModelInfo(ctx, &protocol.ModelInfoRequest{AuthToken: token})
		if err != nil {
			return nil, errors.Wrap(err, "which model the embedding provider embeds with first was not answered")
		}
		model = info.GetName()
	}
	answered, err := router.Search(ctx, &protocol.VectorSearchRequest{AuthToken: token, Index: embeddingsIndex(r.namespace, model), QueryVector: query, TopK: int32(limit)})
	if err != nil {
		return nil, errors.Wrapf(err, "%s was not searched", embeddingsIndex(r.namespace, model))
	}
	hits := make([]storage.VectorHit, 0, len(answered.GetResults()))
	for _, hit := range answered.GetResults() {
		hits = append(hits, storage.VectorHit{ID: hit.GetId(), Distance: hit.GetDistance()})
	}
	return hits, nil
}

// VectorSearchProvided is a vector search provider registering: what the
// embedding store kept while none was, or before it had an index, is offered
// to it, off the caller's time.
func (s *QNTXServer) VectorSearchProvided() {
	for _, here := range s.allMemories() {
		here.index.providerChanged()
		s.indexKeptIn(here)
	}
}
