package server

// "and it should be A2UI native as well"
// "i want A2UI typed sacred error throught the call chain from where it starts to whre it ends"
//
// 「[Opus 5.5] What a Live Activity shows is said to the phone as the A2UI v1.0 surface the island draws」
// 「[Opus 5.5] (teranos/ios-common v0.4 and after, island/shared/Shown.swift), in @teranos/elements' catalog:」
// 「[Opus 5.5] a Pill saying what it says now, holding one Approval with what it is about, its parts as checks」
// 「[Opus 5.5] and its presses as options. What it shows is decided as before (batchShown, approvalShown,」
// 「[Opus 5.5] ended); only the shape it is said in is A2UI's. A press comes back as A2UI's action at」
// 「[Opus 5.5] /api/phones/action and is carried to the path and body the press names, through the same gate.」

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"strings"

	errors "github.com/teranos/sacred-error"

	"github.com/teranos/QNTX/internal/governance"
)

// 「[Opus 5.5] elementsCatalog is the catalog the island draws a surface of.」
const elementsCatalog = "https://github.com/teranos/elements/blob/main/catalog/v1/catalog.json"

// 「[Opus 5.5] phonesActionPath is where every island sends a press: A2UI's action.」
const phonesActionPath = "/api/phones/action"

// 「[Opus 5.5] a2uiDomain is whose word an Error's A2UI code is.」
const a2uiDomain = "a2ui.org"

// 「[Opus 5.5] islandPress is what an option of the Approval does: the path of the node's it asks, what is sent」
// 「[Opus 5.5] there, and what it says once done. It rides in the action's context, as the node said it.」
type islandPress struct {
	Path string            `json:"path"`
	Sent map[string]string `json:"sent"`
	Then string            `json:"then"`
}

// 「[Opus 5.5] islandState is shown said as the Live Activity's state: its A2UI messages, one createSurface」
// 「[Opus 5.5] holding all of it, as each thing said to Apple says all of it. An option's mark is what its press」
// 「[Opus 5.5] does: approve is yes, cancel is no, delay is later.」
func islandState(waits string, shown waitsShown) map[string]any {
	options := []map[string]any{}
	presses := map[string]islandPress{}
	for _, press := range shown.Presses {
		option := map[string]any{"label": press.Says}
		switch press.Does {
		case "approve":
			option["means"] = "yes"
		case "cancel":
			option["means"] = "no"
		case "delay":
			option["mark"] = "later"
		}
		options = append(options, option)
		presses[press.Says] = islandPress{Path: press.Path, Sent: press.Sent, Then: press.Then}
	}
	checks := []map[string]any{}
	for _, part := range shown.Segments {
		checks = append(checks, map[string]any{"name": part.Name, "state": part.State})
	}
	approval := map[string]any{
		"id": "waits", "component": "Approval", "title": shown.Says, "says": shown.Preview,
		"checks": checks, "options": options,
		"value": map[string]any{"@path": "/stands"},
		"action": map[string]any{"event": map[string]any{"name": "decided", "context": map[string]any{
			"waits": waits, "presses": presses, "stands": map[string]any{"@path": "/stands"},
		}}},
	}
	return map[string]any{"a2ui": []any{map[string]any{
		"version": "1.0",
		"createSurface": map[string]any{
			"surfaceId": waits, "catalogId": elementsCatalog,
			"metadata":  map[string]any{"due": shown.Due},
			"dataModel": map[string]any{"title": shown.Says},
			"components": []any{
				map[string]any{"id": "root", "component": "Pill", "title": map[string]any{"@path": "/title"}, "child": "waits"},
				approval,
			},
		},
	}}}
}

// 「[Opus 5.5] islandShown is what one shows as it goes to Apple: what is shown, written as islandState says it.」
type islandShown struct {
	Waits string
	Shown waitsShown
	// "right, so it should be visibly red."
	// 「[Opus 5.5] Failure is an Error the node itself wears on the island, whole: the island draws it red, and a」
	// 「[Opus 5.5] tap opens it in the app (ios-common island/widget, SacredBlock and errorURL). Nil is none.」
	Failure *errors.Error
}

// 「[Opus 5.5] MarshalJSON writes it as the Live Activity's state, its A2UI messages, the Error it wears, and」
// 「[Opus 5.5] the Error a tap opens where that is another: the one shown under it (ios-common, opens).」
func (i islandShown) MarshalJSON() ([]byte, error) {
	state := islandState(i.Waits, i.Shown)
	if i.Failure != nil {
		state["failure"] = *i.Failure
	}
	// "AND PRESSING IT BRINGS ME TO THE ACTUAL ERROR EXPANDED IN APP ?"
	// 「[Opus 5.5] Whether it fits is sentryShown's: what Apple does not take is not shown.」
	if len(i.Shown.opens) > 0 {
		state["opens"] = i.Shown.opens
	}
	// "Thin line between each item."
	if len(i.Shown.shows) > 0 {
		state["shows"] = i.Shown.shows
	}
	if len(i.Shown.rows) > 0 {
		state["rows"] = i.Shown.rows
	}
	if len(i.Shown.head) > 0 {
		state["head"] = i.Shown.head
	}
	if len(i.Shown.side) > 0 {
		state["side"] = i.Shown.side
	}
	if i.Shown.link != "" {
		state["link"] = i.Shown.link
	}
	return json.Marshal(state)
}

// 「[Opus 5.5] islandAction is what an island sends for a press: A2UI's action, with the press the node said in its context.」
type islandAction struct {
	Version string `json:"version"`
	Action  struct {
		SurfaceID string `json:"surfaceId"`
		Context   struct {
			Presses map[string]islandPress `json:"presses"`
			Stands  struct {
				Option string `json:"option"`
			} `json:"stands"`
		} `json:"context"`
	} `json:"action"`
}

// 「[Opus 5.5] HandlePhoneAction carries a press from the island to what it names. No line names this path, so」
// 「[Opus 5.5] ROOT alone reaches it, and the press is carried as the same person through the gate of where it」
// 「[Opus 5.5] goes. What was not done answers with the Error whole: made here where the press was no press, or」
// 「[Opus 5.5] what the path answered received and passed on with this node's one line.」
func (s *QNTXServer) HandlePhoneAction(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	said, err := io.ReadAll(r.Body)
	if err != nil {
		s.answerWhole(w, http.StatusBadRequest, refusedPress("", "the press was not read", err.Error()))
		return
	}
	var asked islandAction
	if err := json.Unmarshal(said, &asked); err != nil || asked.Version != "1.0" {
		why := "it says no A2UI version 1.0"
		if err != nil {
			why = err.Error()
		}
		s.answerWhole(w, http.StatusBadRequest, refusedPress("", "a press is A2UI 1.0's action message", why))
		return
	}
	surface, option := asked.Action.SurfaceID, asked.Action.Context.Stands.Option
	press, named := asked.Action.Context.Presses[option]
	if !named {
		s.answerWhole(w, http.StatusBadRequest, refusedPress(surface, "the island pressed an option the node did not say", option))
		return
	}
	// 「[Opus 5.5] A path of the node's API, and never this one: a press asks the node one thing.」
	if !strings.HasPrefix(press.Path, "/api/") || strings.Contains(press.Path, "..") || press.Path == phonesActionPath {
		s.answerWhole(w, http.StatusBadRequest, refusedPress(surface, "a press names no path of the node's", press.Path))
		return
	}
	// "whether it was the QNTX-App on the phone, the app's island, or a collected tool"
	// 「[Opus 5.5] A release pressed here was pressed on the island: what goes says so (pressedFrom).」
	sent := press.Sent
	if press.Path == collectedPath+"/release" {
		sent = maps.Clone(press.Sent)
		if sent == nil {
			sent = map[string]string{}
		}
		sent["from"] = "the island"
	}
	body, err := json.Marshal(sent)
	if err != nil {
		s.answerWhole(w, http.StatusInternalServerError, refusedPress(surface, "what a press sends did not encode", err.Error()))
		return
	}
	carried := r.Clone(r.Context())
	carried.URL.Path, carried.URL.RawPath, carried.RequestURI = press.Path, "", press.Path
	carried.Body, carried.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	answered := &responseRecorder{ResponseWriter: w, statusCode: http.StatusOK}
	s.served.ServeHTTP(answered, carried)
	if answered.statusCode >= 200 && answered.statusCode < 300 {
		answered.flush(s.logger)
		return
	}
	failure := errors.Pass(
		node.Receive("the node's "+press.Path, string(answered.body)),
		"the node took the island's "+option+" on "+surface+", and "+press.Path+" did not do it")
	s.answerWhole(w, answered.statusCode, failure)
}

// 「[Opus 5.5] refusedPress is a press this node did not take, made here where it was refused, with A2UI's code.」
func refusedPress(surface, title, why string) errors.Error {
	if surface == "" {
		surface = "island"
	}
	return node.Make(errors.What{
		Severity: errors.Warn,
		Context:  errors.Context{Surface: surface},
		Title:    title,
		Why:      why,
		Code:     errors.Code{Domain: a2uiDomain, Reason: "VALIDATION_FAILED"},
	})
}

// 「[Opus 5.5] answerWhole answers with the Error whole, as the island receives it (sacred-error's Receive).」
// 「[Opus 5.5] An answer that does not reach the island is said in the node's log, with the Error it carried.」
func (s *QNTXServer) answerWhole(w http.ResponseWriter, status int, failure errors.Error) {
	raw, err := json.Marshal(failure)
	if err != nil {
		writeError(w, status, governance.Say("and-it-did-not-encode", "title", failure.Title(), "error", err.Error()))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if _, err := w.Write(raw); err != nil {
		s.logger.Errorw("The Error a press was answered with did not reach the island",
			"error_id", failure.ID(), "title", failure.Title(), "error", err)
	}
}
