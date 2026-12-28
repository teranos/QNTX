package embeddings

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	appcfg "github.com/teranos/QNTX/internal/config"

	"github.com/teranos/QNTX/internal/governance"
)

// HandleProject runs configured projection methods on all embeddings.
// POST /api/embeddings/project
func (h *Handler) HandleProject(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, governance.Say("method-not-allowed-2"), http.StatusMethodNotAllowed)
		return
	}

	if h.Service == nil {
		http.Error(w, governance.Say("embedding-service-not-available"), http.StatusServiceUnavailable)
		return
	}

	methods := appcfg.GetStringSlice("embeddings.projection_methods")

	var params *ProjectionParams
	if r.Body != nil {
		var req ProjectionParams
		if err := json.NewDecoder(r.Body).Decode(&req); err == nil {
			if req.NNeighbors != nil || req.MinDist != nil || req.Perplexity != nil {
				params = &req
			}
		}
	}

	model := r.URL.Query().Get("model")

	startTime := time.Now()
	results, err := RunAllProjections(r.Context(), methods, h.Store, h.Service, h.CallReduce, h.Logger, params, model)
	if err != nil {
		h.Logger.Errorw("Projection failed", "methods", methods, "error", err)
		http.Error(w, governance.Say("projection-failed", "err", fmt.Sprintf("%s", err)), http.StatusInternalServerError)
		return
	}

	totalMS := float64(time.Since(startTime).Milliseconds())

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{
		"results":  results,
		"total_ms": totalMS,
	}); err != nil {
		h.Logger.Errorw("Projection result not delivered", "methods", methods, "error", err)
	}
}
