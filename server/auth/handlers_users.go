package auth

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"unicode"

	"github.com/teranos/QNTX/internal/governance"
)

// "could you create a ts Users glyph to let us do the minimal management of users as ROOT ?"

// Every User: the list as the records hold them, and the switch on each of
// them (ADR-031). Cookie-gated the way minting is, so switching a person off is
// not a thing a token gets to do. What somebody else switched off carries their
// name, so the person cannot switch themselves back on; switching a person on
// is undoing whoever switched them off.

// usersCollection answers GET /auth/users.
func (h *Handler) usersCollection(w http.ResponseWriter, r *http.Request, _ Presented) {
	if r.Method != http.MethodGet {
		h.writeError(w, r, http.StatusMethodNotAllowed, governance.Say("method-not-allowed"), nil)
		return
	}
	held, err := h.users.List()
	if err != nil {
		h.logger.Errorw("could not list Users", "error", err)
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-user-store-did-not-answer"), shown{err})
		return
	}
	if held == nil {
		held = []User{}
	}
	h.writeJSON(w, http.StatusOK, held)
}

// handleUserByID routes the switch on one User.
//
//	POST /auth/users/{id}/disable
//	POST /auth/users/{id}/enable
//	POST /auth/users/{id}/name
//	POST /auth/users/{id}/become
//	POST /auth/users/{id}/level
func (h *Handler) handleUserByID(w http.ResponseWriter, r *http.Request, p Presented) {
	if r.Method != http.MethodPost {
		h.writeError(w, r, http.StatusMethodNotAllowed, governance.Say("method-not-allowed"), nil)
		return
	}
	const prefix = "/auth/users/"
	rest := strings.TrimPrefix(r.URL.Path, prefix)
	id, verb, found := strings.Cut(rest, "/")
	if !found || id == "" {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("no-user-id-in", "path", r.URL.Path), nil)
		return
	}
	switch verb {
	case "disable":
		h.switchUser(w, r, p, id, true)
	case "enable":
		h.switchUser(w, r, p, id, false)
	case "name":
		h.nameUser(w, r, p, id)
	case "become":
		h.become(w, r, p, id)
	case "level":
		h.levelUser(w, r, p, id)
	default:
		h.writeError(w, r, http.StatusNotFound, governance.Say("no-such-verb-on-a-user", "verb", verb), nil)
	}
}

// nameUser is ROOT giving a User who has none a display_name, by the rules a
// User naming themselves on arrival is held to.
func (h *Handler) nameUser(w http.ResponseWriter, r *http.Request, p Presented, id string) {
	route, _ := p.Admitted()
	if h.levelOf(route) != LevelRoot {
		h.writeError(w, r, http.StatusForbidden, governance.Say("a-user-is-named-by-root"), nil)
		return
	}
	var body struct {
		DisplayName string `json:"display_name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("the-body-is-not-a-json-object"), err)
		return
	}
	name := strings.TrimSpace(body.DisplayName)
	if name == "" || strings.ContainsFunc(name, unicode.IsControl) {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("display-name-is-one-line-of-text"), nil)
		return
	}
	u, found, err := h.userByID(id)
	if err != nil {
		h.attest(PredicateUnanswered, route, map[string]any{
			"asked": "User store", "doing": "read", "user": id, "error": err.Error(),
		})
		h.writeError(w, r, http.StatusInternalServerError, err.Error(), nil)
		return
	}
	if !found {
		h.writeError(w, r, http.StatusNotFound, governance.Say("no-user", "id", id), nil)
		return
	}
	if refusal, bad := refuseName(u, name); bad {
		h.writeError(w, r, http.StatusBadRequest, refusal, nil)
		return
	}
	u.DisplayName = name
	if err := h.users.Put(u); err != nil {
		h.attest(PredicateUnanswered, route, map[string]any{
			"asked": "User store", "doing": "write", "user": u.ID, "error": err.Error(),
		})
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("user-was-not-written", "id", u.ID), shown{err})
		return
	}
	h.logger.Infow("User named", "user", u.ID, "by", p.UserID, "path", r.URL.Path)
	h.attest(PredicateNamed, route, map[string]any{"user": u.ID, "by": p.UserID, "display_name": name})
	h.writeJSON(w, http.StatusOK, map[string]string{"user": u.ID, "display_name": name})
}

// switchUser is ROOT flipping the switch on the User named by id.
func (h *Handler) switchUser(w http.ResponseWriter, r *http.Request, p Presented, id string, off bool) {
	route, _ := p.Admitted()
	u, found, err := h.userByID(id)
	if err != nil {
		h.attest(PredicateUnanswered, route, map[string]any{
			"asked": "User store", "doing": "read", "user": id, "error": err.Error(),
		})
		h.writeError(w, r, http.StatusInternalServerError, err.Error(), nil)
		return
	}
	if !found {
		h.writeError(w, r, http.StatusNotFound, governance.Say("no-user", "id", id), nil)
		return
	}

	by := p.UserID
	if off {
		u.DisabledBy = by
	} else {
		u.DisabledBy = ""
	}
	if err := h.users.Put(u); err != nil {
		h.attest(PredicateUnanswered, route, map[string]any{
			"asked": "User store", "doing": "write", "user": u.ID, "error": err.Error(),
		})
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("user-was-not-written", "id", u.ID), shown{err})
		return
	}

	if off {
		h.logger.Infow("User switched off", "user", u.ID, "by", by, "path", r.URL.Path)
		h.attest(PredicateUserDisabled, route, map[string]any{"user": u.ID, "by": by})
		h.writeJSON(w, http.StatusOK, map[string]string{"status": "off", "user": u.ID, "disabled_by": by})
		return
	}
	h.logger.Infow("User switched on", "user", u.ID, "by", by, "path", r.URL.Path)
	h.attest(PredicateUserEnabled, route, map[string]any{"user": u.ID, "by": by})
	h.writeJSON(w, http.StatusOK, map[string]string{"status": "on", "user": u.ID})
}

// "can i still not change the role of a User ?"

// The rungs a User is set to: the ones a route reaching a User is admitted at
// (userLevelOf). ROOT is one User and is not set (ADR-031). A User at SUPER or
// ATTESTOR is admitted at no gate yet, so neither is offered.
var userLevels = []Level{LevelUser, LevelPublicRegistration}

func userLevelsSaid() string {
	said := make([]string, len(userLevels))
	for i, level := range userLevels {
		said[i] = string(level)
	}
	return strings.Join(said, ", ")
}

// levelUser is ROOT setting the level a User holds.
func (h *Handler) levelUser(w http.ResponseWriter, r *http.Request, p Presented, id string) {
	// ROOT being somebody is presented as them (asBecome), so their route is not ROOT's and is refused here.
	route, admitted := p.Admitted()
	if !admitted || h.levelOf(route) != LevelRoot {
		h.writeError(w, r, http.StatusForbidden, governance.Say("a-users-level-is-set-by-root"), nil)
		return
	}
	var body struct {
		Level Level `json:"level"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("the-body-is-not-a-json-object-2"), err)
		return
	}
	if !slices.Contains(userLevels, body.Level) {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("a-user-is-one-of-not", "user-levels-said", userLevelsSaid(), "level", string(body.Level)), nil)
		return
	}
	u, found, err := h.userByID(id)
	if err != nil {
		h.attest(PredicateUnanswered, route, map[string]any{
			"asked": "User store", "doing": "read", "user": id, "error": err.Error(),
		})
		h.writeError(w, r, http.StatusInternalServerError, err.Error(), nil)
		return
	}
	if !found {
		h.writeError(w, r, http.StatusNotFound, governance.Say("no-user", "id", id), nil)
		return
	}
	if u.Level == LevelRoot {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("there-is-one-root-user-and-root"), nil)
		return
	}
	from := u.Level
	if from == body.Level {
		h.writeError(w, r, http.StatusConflict, governance.Say("user-is-already", "id", u.ID, "from", string(from)), nil)
		return
	}
	u.Level = body.Level
	if err := h.users.Put(u); err != nil {
		h.attest(PredicateUnanswered, route, map[string]any{
			"asked": "User store", "doing": "write", "user": u.ID, "error": err.Error(),
		})
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("user-was-not-written", "id", u.ID), shown{err})
		return
	}
	h.logger.Infow("User leveled", "user", u.ID, "by", p.UserID, "from", from, "to", u.Level, "path", r.URL.Path)
	h.attest(PredicateLeveled, route, map[string]any{"user": u.ID, "by": p.UserID, "from": string(from), "to": string(u.Level)})
	h.writeJSON(w, http.StatusOK, map[string]string{"user": u.ID, "level": string(u.Level), "was": string(from)})
}
