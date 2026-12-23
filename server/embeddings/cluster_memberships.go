package embeddings

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/teranos/QNTX/internal/governance"
)

// HandleClusterMemberships returns cluster assignments for a list of attestation IDs.
// GET /api/embeddings/clusters/memberships?ids=ID1,ID2,...
func (h *Handler) HandleClusterMemberships(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, governance.Say("method-not-allowed-2"), http.StatusMethodNotAllowed)
		return
	}

	raw := r.URL.Query().Get("ids")
	if raw == "" {
		http.Error(w, governance.Say("ids-parameter-required-comma-separated-attestation-ids"), http.StatusBadRequest)
		return
	}

	ids := strings.Split(raw, ",")

	memberships, err := h.Store.GetClusterMemberships(ids)
	if err != nil {
		h.Logger.Errorw("Failed to get cluster memberships", "n_ids", len(ids), "error", err)
		http.Error(w, governance.Say("failed-to-retrieve-cluster-memberships"), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{"memberships": memberships}); err != nil {
		h.Logger.Errorw("Failed to encode cluster memberships response", "error", err)
	}
}
