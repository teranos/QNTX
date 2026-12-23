package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/sigil"
)

// Embedding as signa: the service a plugin provides (ADR-017), and what the
// node keeps of what it embedded, clustered and projected. Every route of it
// is a sigil, so a subsystem asks it as a person or an agent does.

func (s *QNTXServer) embeddingsSignum() sigil.Signum {
	model := &protocol.Param{Name: "model", Says: governance.Say("embeddings-model")}
	clusterID := &protocol.Param{Name: "cluster_id", Required: true, Says: governance.Say("embeddings-cluster-id")}
	limit := &protocol.Param{Name: "limit", Kind: sigil.Count, Says: governance.Say("embeddings-limit")}
	sigils := []*protocol.Sigil{
		{Name: "generate", Does: governance.Say("embeddings-generate"),
			Takes:  []*protocol.Param{{Name: "text", Required: true, Says: governance.Say("generate-text")}, model},
			Answer: "protocol.EmbedResponse", Http: &protocol.Endpoint{Method: http.MethodPost, Path: "/api/embeddings/generate"}},
		{Name: "generate batch", Does: governance.Say("embeddings-generate-batch"),
			Takes:  []*protocol.Param{{Name: "texts", Required: true, Kind: sigil.List, Says: governance.Say("generate-batch-texts")}, model},
			Answer: "protocol.BatchEmbedResponse", Http: &protocol.Endpoint{Method: http.MethodPost, Path: "/api/embeddings/generate/batch"}},
		{Name: "batch", Does: governance.Say("embeddings-batch"),
			Takes: []*protocol.Param{{Name: "attestation_ids", Required: true, Kind: sigil.List, Says: governance.Say("batch-attestation-ids")}},
			Http:  &protocol.Endpoint{Method: http.MethodPost, Path: "/api/embeddings/batch"}},
		{Name: "cluster", Does: governance.Say("embeddings-cluster"),
			Takes: []*protocol.Param{model,
				{Name: "min_cluster_size", Kind: sigil.Count, Says: governance.Say("cluster-min-cluster-size")},
				{Name: "cluster_threshold", Says: governance.Say("cluster-cluster-threshold")},
				{Name: "cluster_match_threshold", Says: governance.Say("cluster-cluster-match-threshold")}},
			Http: &protocol.Endpoint{Method: http.MethodPost, Path: "/api/embeddings/cluster"}},
		{Name: "clusters", Does: governance.Say("embeddings-clusters"),
			Http: &protocol.Endpoint{Method: http.MethodGet, Path: "/api/embeddings/clusters"}},
		{Name: "samples", Does: governance.Say("embeddings-samples"),
			Takes: []*protocol.Param{clusterID, {Name: "size", Kind: sigil.Count, Says: governance.Say("samples-size")}},
			Http:  &protocol.Endpoint{Method: http.MethodGet, Path: "/api/embeddings/clusters/samples"}},
		{Name: "members", Does: governance.Say("embeddings-members"),
			Takes: []*protocol.Param{clusterID, limit},
			Http:  &protocol.Endpoint{Method: http.MethodGet, Path: "/api/embeddings/clusters/members"}},
		{Name: "memberships", Does: governance.Say("embeddings-memberships"),
			Takes: []*protocol.Param{{Name: "ids", Required: true, Says: governance.Say("memberships-ids")}},
			Http:  &protocol.Endpoint{Method: http.MethodGet, Path: "/api/embeddings/clusters/memberships"}},
		{Name: "by-source", Does: governance.Say("embeddings-by-source"),
			Takes: []*protocol.Param{{Name: "source_ids", Required: true, Kind: sigil.List, Says: governance.Say("by-source-source-ids")}},
			Http:  &protocol.Endpoint{Method: http.MethodPost, Path: "/api/embeddings/by-source"}},
		{Name: "timeline", Does: governance.Say("embeddings-timeline"),
			Http: &protocol.Endpoint{Method: http.MethodGet, Path: "/api/embeddings/cluster-timeline"}},
		{Name: "info", Does: governance.Say("embeddings-info"),
			Http: &protocol.Endpoint{Method: http.MethodGet, Path: "/api/embeddings/info"}},
		{Name: "unembedded", Does: governance.Say("embeddings-unembedded"),
			Takes: []*protocol.Param{limit},
			Http:  &protocol.Endpoint{Method: http.MethodGet, Path: "/api/embeddings/unembedded"}},
		{Name: "project", Does: governance.Say("embeddings-project"),
			Takes: []*protocol.Param{model,
				{Name: "n_neighbors", Says: governance.Say("project-n-neighbors")},
				{Name: "min_dist", Says: governance.Say("project-min-dist")},
				{Name: "perplexity", Says: governance.Say("project-perplexity")}},
			Http: &protocol.Endpoint{Method: http.MethodPost, Path: "/api/embeddings/project"}},
		{Name: "projections", Does: governance.Say("embeddings-projections"),
			Http: &protocol.Endpoint{Method: http.MethodGet, Path: "/api/embeddings/projections"}},
	}
	for _, held := range sigils {
		held.Surfaces = providedSurfaces
	}
	takes := map[string][]*protocol.Param{}
	for _, held := range sigils {
		takes[held.GetName()] = held.GetTakes()
	}
	handled := func(name, method, path string) sigil.Answer {
		return s.throughHandler(name, method, path, takes[name])
	}
	return sigil.Signum{
		Signum: &protocol.Signum{
			Name:        "embeddings",
			Description: governance.Say("embeddings"),
			Tags:        []string{"embeddings", "vectors", "clusters"},
			Sigils:      sigils,
		},
		Answers: map[string]sigil.Answer{
			"generate":       s.embeddingsGenerate,
			"generate batch": s.embeddingsBatch,
			"batch":          handled("batch", http.MethodPost, "/api/embeddings/batch"),
			"cluster":        handled("cluster", http.MethodPost, "/api/embeddings/cluster"),
			"clusters":       handled("clusters", http.MethodGet, "/api/embeddings/clusters"),
			"samples":        handled("samples", http.MethodGet, "/api/embeddings/clusters/samples"),
			"members":        handled("members", http.MethodGet, "/api/embeddings/clusters/members"),
			"memberships":    handled("memberships", http.MethodGet, "/api/embeddings/clusters/memberships"),
			"by-source":      handled("by-source", http.MethodPost, "/api/embeddings/by-source"),
			"timeline":       handled("timeline", http.MethodGet, "/api/embeddings/cluster-timeline"),
			"info":           handled("info", http.MethodGet, "/api/embeddings/info"),
			"unembedded":     handled("unembedded", http.MethodGet, "/api/embeddings/unembedded"),
			"project":        handled("project", http.MethodPost, "/api/embeddings/project"),
			"projections":    handled("projections", http.MethodGet, "/api/embeddings/projections"),
		},
	}
}

func (s *QNTXServer) searchSignum() sigil.Signum {
	return sigil.Signum{
		Signum: &protocol.Signum{
			Name:        "search",
			Description: governance.Say("search"),
			Tags:        []string{"search", "semantic", "embeddings"},
			Sigils: []*protocol.Sigil{{
				Name: "semantic",
				Does: governance.Say("search-semantic"),
				Takes: []*protocol.Param{
					{Name: "q", Required: true, Says: governance.Say("search-semantic-q")},
					{Name: "limit", Kind: sigil.Count, Says: governance.Say("search-semantic-limit")},
					{Name: "threshold", Says: governance.Say("search-semantic-threshold")},
					{Name: "cluster_id", Says: governance.Say("search-semantic-cluster-id")},
				},
				Http:     &protocol.Endpoint{Method: http.MethodGet, Path: "/api/search/semantic"},
				Surfaces: providedSurfaces,
			}},
		},
		Answers: map[string]sigil.Answer{"semantic": s.throughHandler("semantic", http.MethodGet, "/api/search/semantic", nil)},
	}
}

// embeddingsRoute is the handler that answered a route of embeddings before it
// was a sigil, by the sigil's name, or nil before the handler is made.
func (s *QNTXServer) embeddingsRoute(name string) http.HandlerFunc {
	h := s.embeddingsHandler
	if h == nil {
		return nil
	}
	return map[string]http.HandlerFunc{
		"batch":       h.HandleEmbeddingBatch,
		"cluster":     h.HandleCluster,
		"clusters":    h.HandleEmbeddingClusters,
		"samples":     h.HandleClusterSamples,
		"members":     h.HandleClusterMembers,
		"memberships": h.HandleClusterMemberships,
		"by-source":   h.HandleEmbeddingsBySource,
		"timeline":    h.HandleClusterTimeline,
		"info":        h.HandleEmbeddingInfo,
		"unembedded":  h.HandleUnembeddedPage,
		"project":     h.HandleProject,
		"projections": h.HandleEmbeddingProjections,
		"semantic":    h.HandleSemanticSearch,
	}[name]
}

// throughHandler answers a sigil by the handler that answered its route
// before it was one: what arrived goes in as the query, and as the JSON body
// where the method carries one, with who is asking in the context; what the
// handler wrote is the answer, and what it refused with is the refusal.
func (s *QNTXServer) throughHandler(name, method, path string, takes []*protocol.Param) sigil.Answer {
	return func(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
		handler := s.embeddingsRoute(name)
		if handler == nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("embeddings-are-not-served-on-this-node")}
		}
		arrived := countsAsNumbers(sigil.Arrived(ctx), sent, takes)
		query := url.Values{}
		for key, value := range arrived {
			switch v := value.(type) {
			case string:
				query.Set(key, v)
			case float64:
				query.Set(key, strconv.FormatFloat(v, 'f', -1, 64))
			case bool:
				query.Set(key, strconv.FormatBool(v))
			case int:
				query.Set(key, strconv.Itoa(v))
			}
		}
		var body io.Reader = http.NoBody
		if carriesBody(method) {
			raw, err := json.Marshal(arrived)
			if err != nil {
				return nil, &protocol.Refusal{Why: sigil.Invalid, Says: governance.Say("what-was-sent-to-does-not-write", "name", name, "error", err.Error())}
			}
			body = bytes.NewReader(raw)
		}
		target := path
		if encoded := query.Encode(); encoded != "" {
			target += "?" + encoded
		}
		req, err := http.NewRequestWithContext(ctx, method, target, body)
		if err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("could-not-be-asked", "name", name, "error", err.Error())}
		}
		req.Header.Set("Content-Type", "application/json")
		written := &handlerWrote{header: http.Header{}}
		handler(written, req)
		says := strings.TrimSpace(written.body.String())
		switch {
		case written.status == 0 || written.status < 300:
			if says == "" {
				return nil, nil
			}
			return json.RawMessage(written.body.Bytes()), nil
		case written.status == http.StatusNotFound:
			return nil, &protocol.Refusal{Why: sigil.NotFound, Says: says}
		case written.status == http.StatusForbidden:
			return nil, &protocol.Refusal{Why: sigil.NotAllowed, Says: says}
		case written.status < 500:
			return nil, &protocol.Refusal{Why: sigil.Invalid, Says: says}
		}
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: says}
	}
}

// handlerWrote holds what a handler wrote, to be handed on as an answer.
type handlerWrote struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (w *handlerWrote) Header() http.Header { return w.header }

func (w *handlerWrote) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *handlerWrote) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(b)
}

// countsAsNumbers is what arrived, with each count the sigil takes as the
// number it was read as, so a "7" sent as text reaches a handler that decodes
// an int. What arrived is not changed.
func countsAsNumbers(arrived map[string]any, sent sigil.Sent, takes []*protocol.Param) map[string]any {
	handed := map[string]any{}
	for key, value := range arrived {
		handed[key] = value
	}
	for _, param := range takes {
		if param.GetKind() != sigil.Count || sent[param.GetName()] == "" {
			continue
		}
		if n, err := strconv.Atoi(sent[param.GetName()]); err == nil {
			handed[param.GetName()] = n
		}
	}
	return handed
}
