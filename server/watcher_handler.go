package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/ats/watcher"
	"github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/internal/governance"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

// maxRecentFires caps what one list call will read per watcher. The panel asks
// for three; nothing needs a caller to be able to ask for a history.
const maxRecentFires = 10

// WatcherHandler serves watcher CRUD and queue stats endpoints.
type WatcherHandler struct {
	engine *watcher.Engine
	logger *zap.SugaredLogger
	// Resolves the fires' attestation ids, the whole page in one call. An id
	// alone cannot be drawn as a row, and one call per id is one store round
	// trip per fire — against parquet, one object-store listing per fire.
	byIDs func(ids []string) (map[string]*types.As, error)
}

// NewWatcherHandler creates a handler for watcher endpoints.
func NewWatcherHandler(engine *watcher.Engine, logger *zap.SugaredLogger,
	byIDs func(ids []string) (map[string]*types.As, error)) *WatcherHandler {
	return &WatcherHandler{engine: engine, logger: logger, byIDs: byIDs}
}

// HandleWatchers handles watcher CRUD operations
// Routes:
//
//	GET    /api/watchers       - List all watchers
//	POST   /api/watchers       - Create a new watcher
//	GET    /api/watchers/{id}  - Get a watcher by ID
//	PUT    /api/watchers/{id}  - Update a watcher
//	DELETE /api/watchers/{id}  - Delete a watcher
func (h *WatcherHandler) HandleWatchers(w http.ResponseWriter, r *http.Request) {
	if h.engine == nil {
		writeRichError(w, h.logger, errors.New("watcher engine not initialized"), http.StatusServiceUnavailable)
		return
	}

	// Extract ID from path if present
	path := strings.TrimPrefix(r.URL.Path, "/api/watchers")
	path = strings.TrimPrefix(path, "/")
	watcherID := path

	switch r.Method {
	case http.MethodGet:
		if watcherID == "" {
			h.handleListWatchers(w, r)
		} else {
			h.handleGetWatcher(w, r, watcherID)
		}
	case http.MethodPost:
		h.handleCreateWatcher(w, r)
	case http.MethodPut:
		if watcherID == "" {
			http.Error(w, governance.Say("watcher-id-required"), http.StatusBadRequest)
			return
		}
		h.handleUpdateWatcher(w, r, watcherID)
	case http.MethodDelete:
		if watcherID == "" {
			http.Error(w, governance.Say("watcher-id-required"), http.StatusBadRequest)
			return
		}
		h.handleDeleteWatcher(w, r, watcherID)
	default:
		http.Error(w, governance.Say("method-not-allowed-2"), http.StatusMethodNotAllowed)
	}
}

func (h *WatcherHandler) handleListWatchers(w http.ResponseWriter, r *http.Request) {
	enabledOnly := r.URL.Query().Get("enabled") == "true"

	stored, err := h.engine.GetStore().List(r.Context(), enabledOnly)
	if err != nil {
		writeRichError(w, h.logger, errors.Wrap(err, "failed to list watchers"), http.StatusInternalServerError)
		return
	}

	// The standing table is running and is in no store, so a list that read
	// only the store would show a node watching less than it watches.
	watchers := append(watcher.Standing(), stored...)

	// ?fires=N asks what set each watcher off. Off by default: it is a query
	// per watcher, and most callers want the declarations.
	wanted := 0
	if raw := r.URL.Query().Get("fires"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			writeRichError(w, h.logger,
				errors.Newf("fires must be a count, got %q", raw), http.StatusBadRequest)
			return
		}
		wanted = min(n, maxRecentFires)
	}

	response := make([]WatcherResponse, len(watchers))
	fired := make([][]storage.Fire, len(watchers))
	var ids []string
	seen := map[string]bool{}

	for i, each := range watchers {
		response[i] = watcherToResponse(each)
		response[i].Standing = watcher.IsStanding(each.ID)

		// A standing watcher tells and runs nothing, so it has no fires, and
		// the store it is not held in has no stream to read for it.
		if wanted == 0 || response[i].Standing {
			continue
		}
		fires, err := h.engine.GetStore().RecentFires(r.Context(), each.ID, wanted)
		if err != nil {
			// One unreadable stream is not a failed list. The watcher comes
			// back without its fires rather than the whole call failing.
			h.logger.Warnw("Could not read recent fires",
				"watcher_id", each.ID, "error", err)
			continue
		}
		fired[i] = fires
		for _, f := range fires {
			if f.AttestationID == "" || seen[f.AttestationID] {
				continue
			}
			seen[f.AttestationID] = true
			ids = append(ids, f.AttestationID)
		}
	}

	// Every fire on the page in one call. A miss here costs the causes, not
	// the listing, so it is logged and the fires go back carrying their ids.
	var held map[string]*types.As
	if len(ids) > 0 && h.byIDs != nil {
		found, err := h.byIDs(ids)
		if err != nil {
			h.logger.Warnw("Could not resolve what fired the watchers",
				"attestation_ids", len(ids), "error", err)
		} else {
			held = found
		}
	}

	// An id cannot be drawn as a result row, so the attestation rides along.
	// One that has gone is left as an id rather than dropping the fire.
	for i, fires := range fired {
		if len(fires) == 0 {
			continue
		}
		out := make([]WatcherFire, len(fires))
		for j, f := range fires {
			out[j] = WatcherFire{
				AtMs:          f.AtMs,
				AttestationID: f.AttestationID,
				Error:         f.Error,
				Attestation:   f.Attestation,
			}
			if as := held[f.AttestationID]; as != nil {
				out[j].Attestation = as
			}
		}
		response[i].RecentFires = out
	}

	respond(w, h.logger, http.StatusOK, response)
}

func (h *WatcherHandler) handleGetWatcher(w http.ResponseWriter, r *http.Request, id string) {
	// A standing watcher is held in no store, so asking one for it answers not
	// found about something that is running.
	for _, each := range watcher.Standing() {
		if each.ID != id {
			continue
		}
		answer := watcherToResponse(each)
		answer.Standing = true
		respond(w, h.logger, http.StatusOK, answer)
		return
	}

	held, err := h.engine.GetStore().Get(r.Context(), id)
	if err != nil {
		if errors.Is(err, errors.ErrNotFound) {
			writeRichError(w, h.logger, err, http.StatusNotFound)
		} else {
			writeRichError(w, h.logger, errors.Wrap(err, "failed to get watcher"), http.StatusInternalServerError)
		}
		return
	}

	respond(w, h.logger, http.StatusOK, watcherToResponse(held))
}

// refuseStanding turns away a write to a watcher this build is born with.
//
// A standing row is not held in a store, so writing one would put a row in the
// store that the engine then ignores — saved, doing nothing, and looking to the
// next reader like the thing that is running.
func (h *WatcherHandler) refuseStanding(w http.ResponseWriter, id string) bool {
	if !watcher.IsStanding(id) {
		return false
	}
	writeRichError(w, h.logger, errors.Newf(
		"%s is what this node is born watching and is not held in a store; "+
			"it cannot be created, changed or deleted", id), http.StatusConflict)
	return true
}

func (h *WatcherHandler) handleCreateWatcher(w http.ResponseWriter, r *http.Request) {
	var req WatcherCreateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeRichError(w, h.logger, errors.Wrap(err, "invalid request body"), http.StatusBadRequest)
		return
	}

	// Validate required fields
	if req.ID == "" {
		writeRichError(w, h.logger, errors.New("id is required"), http.StatusBadRequest)
		return
	}
	if h.refuseStanding(w, req.ID) {
		return
	}
	if req.Name == "" {
		writeRichError(w, h.logger, errors.New("name is required"), http.StatusBadRequest)
		return
	}
	if req.ActionType == "" {
		writeRichError(w, h.logger, errors.New("action_type is required"), http.StatusBadRequest)
		return
	}
	switch req.ActionType {
	case "python", "webhook":
		if req.ActionData == "" {
			writeRichError(w, h.logger, errors.New("action_data is required for python/webhook watchers"), http.StatusBadRequest)
			return
		}
	case "plugin_execute", "element_execute":
		if req.ActionData == "" {
			writeRichError(w, h.logger, errors.Newf("action_data is required for %s watchers", req.ActionType), http.StatusBadRequest)
			return
		}
	case "semantic_match":
		if req.SemanticQuery == "" {
			writeRichError(w, h.logger, errors.New("semantic_query is required for semantic_match watchers"), http.StatusBadRequest)
			return
		}
	default:
		writeRichError(w, h.logger, errors.Newf("invalid action_type: %s", req.ActionType), http.StatusBadRequest)
		return
	}

	// Build watcher
	watcher := &storage.Watcher{
		ID:   req.ID,
		Name: req.Name,
		Filter: types.AxFilter{
			Subjects:   req.Subjects,
			Predicates: req.Predicates,
			Contexts:   req.Contexts,
			Actors:     req.Actors,
			// A side the request names no time for is unbounded.
			TimeStart: types.Unbounded(),
			TimeEnd:   types.Unbounded(),
		},
		ActionType:        storage.ActionType(req.ActionType),
		ActionData:        req.ActionData,
		SemanticQuery:     req.SemanticQuery,
		SemanticThreshold: req.SemanticThreshold,
		MaxFiresPerSecond: config.GetInt("watcher.max_fires_per_second"),
		Enabled:           true,
	}

	if req.MaxFiresPerSecond != nil {
		watcher.MaxFiresPerSecond = *req.MaxFiresPerSecond
	}
	if req.Enabled != nil {
		watcher.Enabled = *req.Enabled
	}

	// Parse time filters
	if req.TimeStart != "" {
		t, err := time.Parse(time.RFC3339, req.TimeStart)
		if err != nil {
			writeRichError(w, h.logger, errors.Wrap(err, "invalid time_start format (use RFC3339)"), http.StatusBadRequest)
			return
		}
		watcher.Filter.TimeStart = types.BoundAt(t)
	}
	if req.TimeEnd != "" {
		t, err := time.Parse(time.RFC3339, req.TimeEnd)
		if err != nil {
			writeRichError(w, h.logger, errors.Wrap(err, "invalid time_end format (use RFC3339)"), http.StatusBadRequest)
			return
		}
		watcher.Filter.TimeEnd = types.BoundAt(t)
	}

	// Create watcher
	if err := h.engine.GetStore().Create(r.Context(), watcher); err != nil {
		writeRichError(w, h.logger, errors.Wrap(err, "failed to create watcher"), http.StatusInternalServerError)
		return
	}

	// The watcher is stored. If the engine will not take it, it is stored and
	// dead, and 201 alone would say it is watching.
	response := watcherToResponse(watcher)
	if err := h.engine.ReloadWatchers(); err != nil {
		h.logger.Errorw("Failed to reload watchers after create", "error", err)
		response.Warning = "stored, but the engine did not reload it — it will not fire until QNTX restarts: " + err.Error()
	}

	respond(w, h.logger, http.StatusCreated, response)
}

func (h *WatcherHandler) handleUpdateWatcher(w http.ResponseWriter, r *http.Request, id string) {
	if h.refuseStanding(w, id) {
		return
	}

	// Get existing watcher
	existing, err := h.engine.GetStore().Get(r.Context(), id)
	if err != nil {
		if errors.Is(err, errors.ErrNotFound) {
			writeRichError(w, h.logger, err, http.StatusNotFound)
		} else {
			writeRichError(w, h.logger, errors.Wrap(err, "failed to get watcher"), http.StatusInternalServerError)
		}
		return
	}

	var req WatcherCreateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeRichError(w, h.logger, errors.Wrap(err, "invalid request body"), http.StatusBadRequest)
		return
	}

	// Update fields if provided
	if req.Name != "" {
		existing.Name = req.Name
	}
	if req.Subjects != nil {
		existing.Filter.Subjects = req.Subjects
	}
	if req.Predicates != nil {
		existing.Filter.Predicates = req.Predicates
	}
	if req.Contexts != nil {
		existing.Filter.Contexts = req.Contexts
	}
	if req.Actors != nil {
		existing.Filter.Actors = req.Actors
	}
	if req.ActionType != "" {
		existing.ActionType = storage.ActionType(req.ActionType)
	}
	if req.ActionData != "" {
		existing.ActionData = req.ActionData
	}
	if req.MaxFiresPerSecond != nil {
		existing.MaxFiresPerSecond = *req.MaxFiresPerSecond
	}
	if req.Enabled != nil {
		existing.Enabled = *req.Enabled
	}
	if req.TimeStart != "" {
		t, err := time.Parse(time.RFC3339, req.TimeStart)
		if err != nil {
			writeRichError(w, h.logger, errors.Wrap(err, "invalid time_start format"), http.StatusBadRequest)
			return
		}
		existing.Filter.TimeStart = types.BoundAt(t)
	}
	if req.TimeEnd != "" {
		t, err := time.Parse(time.RFC3339, req.TimeEnd)
		if err != nil {
			writeRichError(w, h.logger, errors.Wrap(err, "invalid time_end format"), http.StatusBadRequest)
			return
		}
		existing.Filter.TimeEnd = types.BoundAt(t)
	}
	if req.SemanticQuery != "" {
		existing.SemanticQuery = req.SemanticQuery
	}
	if req.SemanticThreshold > 0 {
		existing.SemanticThreshold = req.SemanticThreshold
	}

	// Update in DB
	if err := h.engine.GetStore().Update(r.Context(), existing); err != nil {
		writeRichError(w, h.logger, errors.Wrap(err, "failed to update watcher"), http.StatusInternalServerError)
		return
	}

	// The row changed. Without a reload the engine keeps running the old one.
	response := watcherToResponse(existing)
	if err := h.engine.ReloadWatchers(); err != nil {
		h.logger.Errorw("Failed to reload watchers after update", "error", err)
		response.Warning = "saved, but the engine is still running the previous version: " + err.Error()
	}

	respond(w, h.logger, http.StatusOK, response)
}

func (h *WatcherHandler) handleDeleteWatcher(w http.ResponseWriter, r *http.Request, id string) {
	if h.refuseStanding(w, id) {
		return
	}

	// Verify watcher exists
	if _, err := h.engine.GetStore().Get(r.Context(), id); err != nil {
		if errors.Is(err, errors.ErrNotFound) {
			writeRichError(w, h.logger, err, http.StatusNotFound)
		} else {
			writeRichError(w, h.logger, errors.Wrap(err, "failed to get watcher"), http.StatusInternalServerError)
		}
		return
	}

	// Delete
	if err := h.engine.GetStore().Delete(r.Context(), id); err != nil {
		writeRichError(w, h.logger, errors.Wrap(err, "failed to delete watcher"), http.StatusInternalServerError)
		return
	}

	// 204 carries no body, so a delete the engine did not act on needs 200
	// and something to say — it is still firing.
	if err := h.engine.ReloadWatchers(); err != nil {
		h.logger.Errorw("Failed to reload watchers after delete", "error", err)
		respond(w, h.logger, http.StatusOK, map[string]string{
			"deleted": id,
			"warning": "deleted, but the engine did not reload — it keeps firing until QNTX restarts: " + err.Error(),
		})
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// HandleWatcherQueueStats returns execution queue statistics
func (h *WatcherHandler) HandleWatcherQueueStats(w http.ResponseWriter, r *http.Request) {
	if h.engine == nil {
		writeRichError(w, h.logger, errors.New("watcher engine not initialized"), http.StatusServiceUnavailable)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, governance.Say("method-not-allowed-2"), http.StatusMethodNotAllowed)
		return
	}

	stats, err := h.engine.GetQueueStore().Stats()
	if err != nil {
		writeRichError(w, h.logger, errors.Wrap(err, "failed to get queue stats"), http.StatusInternalServerError)
		return
	}

	respond(w, h.logger, http.StatusOK, stats)
}
