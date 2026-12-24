package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/plugin/grpc/services"
	"github.com/teranos/QNTX/server/reach"
	"github.com/teranos/QNTX/server/sigil"
)

// The services plugins provide, as signa: vector search (ADR-016) and
// embedding (ADR-017), each answered through the router the provider plugin
// registered with. Asked over HTTP and by subsystems; not everything needs to
// be a sigil an LLM calls.

const vectorsPath = "/api/vectors/{index}"

// providedSurfaces is where the provided services are asked.
var providedSurfaces = []string{reach.OverHTTP, reach.OverSubsystem}

func (s *QNTXServer) vectorsSignum() sigil.Signum {
	index := &protocol.Param{Name: "index", Required: true, Says: governance.Say("vectors-index")}
	return sigil.Signum{
		Signum: &protocol.Signum{
			Name:        "vectors",
			Description: governance.Say("vectors"),
			Tags:        []string{"vectors", "search", "embeddings"},
			Sigils: []*protocol.Sigil{
				{
					Name: "create index",
					Does: governance.Say("vectors-create-index"),
					Takes: []*protocol.Param{index,
						{Name: "dimensions", Required: true, Kind: sigil.Count, Says: governance.Say("vectors-create-index-dimensions")}},
					Answer:   "protocol.CreateIndexResponse",
					Http:     &protocol.Endpoint{Method: http.MethodPut, Path: vectorsPath},
					Surfaces: providedSurfaces,
				},
				{
					Name: "add",
					Does: governance.Say("vectors-add"),
					Takes: []*protocol.Param{index,
						{Name: "vectors", Required: true, Kind: sigil.List, Says: governance.Say("vectors-add-vectors")}},
					Answer:   "protocol.AddVectorsResponse",
					Http:     &protocol.Endpoint{Method: http.MethodPost, Path: vectorsPath + "/add"},
					Surfaces: providedSurfaces,
				},
				{
					Name: "delete",
					Does: governance.Say("vectors-delete"),
					Takes: []*protocol.Param{index,
						{Name: "ids", Required: true, Kind: sigil.List, Says: governance.Say("vectors-delete-ids")}},
					Answer:   "protocol.DeleteVectorsResponse",
					Http:     &protocol.Endpoint{Method: http.MethodPost, Path: vectorsPath + "/delete"},
					Surfaces: providedSurfaces,
				},
				{
					Name: "holds",
					Does: governance.Say("vectors-holds"),
					Takes: []*protocol.Param{index,
						{Name: "ids", Required: true, Kind: sigil.List, Says: governance.Say("vectors-holds-ids")}},
					Answer:   "protocol.HoldsResponse",
					Http:     &protocol.Endpoint{Method: http.MethodPost, Path: vectorsPath + "/holds"},
					Surfaces: providedSurfaces,
				},
				{
					Name: "search",
					Does: governance.Say("vectors-search"),
					Takes: []*protocol.Param{index,
						{Name: "vector", Required: true, Kind: sigil.List, Says: governance.Say("vectors-search-vector")},
						{Name: "top_k", Required: true, Kind: sigil.Count, Says: governance.Say("vectors-search-top-k")}},
					Answer:   "protocol.VectorSearchResponse",
					Http:     &protocol.Endpoint{Method: http.MethodPost, Path: vectorsPath + "/search"},
					Surfaces: providedSurfaces,
				},
			},
		},
		Answers: map[string]sigil.Answer{
			"create index": s.vectorsCreateIndex,
			"add":          s.vectorsAdd,
			"delete":       s.vectorsDelete,
			"holds":        s.vectorsHolds,
			"search":       s.vectorsSearch,
		},
	}
}

// failedProvided is a provided service that did not answer, in its words.
func failedProvided(service string, err error) *protocol.Refusal {
	return &protocol.Refusal{Why: sigil.Failed, Says: service + ": " + err.Error()}
}

// vectorRouter is the vector search router and the token it was handed, or
// why there is none.
func (s *QNTXServer) vectorRouter() (*services.VectorSearchServer, string, *protocol.Refusal) {
	if s.servicesManager == nil {
		return nil, "", &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-node-runs-no-services-for-plugins")}
	}
	router := s.servicesManager.GetVectorSearchRouter()
	if router == nil {
		return nil, "", &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-node-runs-no-vector-search-service")}
	}
	return router, s.servicesManager.Endpoints().AuthToken, nil
}

// embeddingRouter is the embedding router and the token it was handed, or why
// there is none.
func (s *QNTXServer) embeddingRouter() (*services.EmbeddingServer, string, *protocol.Refusal) {
	if s.servicesManager == nil {
		return nil, "", &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-node-runs-no-services-for-plugins-2")}
	}
	router := s.servicesManager.GetEmbeddingRouter()
	if router == nil {
		return nil, "", &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-node-runs-no-embedding-service")}
	}
	return router, s.servicesManager.Endpoints().AuthToken, nil
}

// listOf is a list param read into into, or the refusal naming it.
func listOf(sent sigil.Sent, param string, into any) *protocol.Refusal {
	if err := json.Unmarshal([]byte(sent[param]), into); err != nil {
		return &protocol.Refusal{Why: sigil.Invalid, Param: param, Says: governance.Say("does-not-read", "param", param, "error", err.Error())}
	}
	return nil
}

// sentCount is a count param as the RPC carries it: sigil.Read has refused
// one that is no count, and one past what an int32 holds is refused here.
func sentCount(sent sigil.Sent, param string) (int32, *protocol.Refusal) {
	n, err := strconv.ParseInt(sent[param], 10, 32)
	if err != nil {
		return 0, &protocol.Refusal{Why: sigil.Invalid, Param: param, Says: governance.Say("is-which-is-more-than-an-index", "param", param, "sent", sent[param])}
	}
	return int32(n), nil
}

func (s *QNTXServer) vectorsCreateIndex(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	dimensions, refused := sentCount(sent, "dimensions")
	if refused != nil {
		return nil, refused
	}
	router, token, refused := s.vectorRouter()
	if refused != nil {
		return nil, refused
	}
	answered, err := router.CreateIndex(ctx, &protocol.CreateIndexRequest{AuthToken: token, Name: sent["index"], Dimensions: dimensions})
	if err != nil {
		return nil, failedProvided("vector search", err)
	}
	return answered, nil
}

// vectorEntry is one vector as the add sigil takes it.
type vectorEntry struct {
	ID       string    `json:"id"`
	Vector   []float32 `json:"vector"`
	Revision int64     `json:"revision"`
}

func (s *QNTXServer) vectorsAdd(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	var entries []vectorEntry
	if refused := listOf(sent, "vectors", &entries); refused != nil {
		return nil, refused
	}
	vectors := make([]*protocol.VectorEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.ID == "" {
			return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "vectors", Says: governance.Say("a-vector-was-sent-with-no-id")}
		}
		vectors = append(vectors, &protocol.VectorEntry{Id: entry.ID, Vector: entry.Vector, Revision: entry.Revision})
	}
	router, token, refused := s.vectorRouter()
	if refused != nil {
		return nil, refused
	}
	answered, err := router.AddVectors(ctx, &protocol.AddVectorsRequest{AuthToken: token, Index: sent["index"], Vectors: vectors})
	if err != nil {
		return nil, failedProvided("vector search", err)
	}
	return answered, nil
}

func (s *QNTXServer) vectorsDelete(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	var ids []string
	if refused := listOf(sent, "ids", &ids); refused != nil {
		return nil, refused
	}
	router, token, refused := s.vectorRouter()
	if refused != nil {
		return nil, refused
	}
	answered, err := router.DeleteVectors(ctx, &protocol.DeleteVectorsRequest{AuthToken: token, Index: sent["index"], Ids: ids})
	if err != nil {
		return nil, failedProvided("vector search", err)
	}
	return answered, nil
}

func (s *QNTXServer) vectorsHolds(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	var ids []string
	if refused := listOf(sent, "ids", &ids); refused != nil {
		return nil, refused
	}
	router, token, refused := s.vectorRouter()
	if refused != nil {
		return nil, refused
	}
	answered, err := router.Holds(ctx, &protocol.HoldsRequest{AuthToken: token, Index: sent["index"], Ids: ids})
	if err != nil {
		return nil, failedProvided("vector search", err)
	}
	return answered, nil
}

func (s *QNTXServer) vectorsSearch(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	var vector []float32
	if refused := listOf(sent, "vector", &vector); refused != nil {
		return nil, refused
	}
	topK, refused := sentCount(sent, "top_k")
	if refused != nil {
		return nil, refused
	}
	router, token, refused := s.vectorRouter()
	if refused != nil {
		return nil, refused
	}
	answered, err := router.Search(ctx, &protocol.VectorSearchRequest{AuthToken: token, Index: sent["index"], QueryVector: vector, TopK: topK})
	if err != nil {
		return nil, failedProvided("vector search", err)
	}
	return answered, nil
}

func (s *QNTXServer) embeddingsGenerate(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	router, token, refused := s.embeddingRouter()
	if refused != nil {
		return nil, refused
	}
	answered, err := router.Embed(ctx, &protocol.EmbedRequest{AuthToken: token, Text: sent["text"], Model: sent["model"]})
	if err != nil {
		return nil, failedProvided("embedding", err)
	}
	return answered, nil
}

func (s *QNTXServer) embeddingsBatch(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	var texts []string
	if refused := listOf(sent, "texts", &texts); refused != nil {
		return nil, refused
	}
	router, token, refused := s.embeddingRouter()
	if refused != nil {
		return nil, refused
	}
	answered, err := router.BatchEmbed(ctx, &protocol.BatchEmbedRequest{AuthToken: token, Texts: texts, Model: sent["model"]})
	if err != nil {
		return nil, failedProvided("embedding", err)
	}
	return answered, nil
}
