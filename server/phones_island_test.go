package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	errors "github.com/teranos/sacred-error"
)

// "and it should be A2UI native as well"

// 「[Opus 5.5] What a batch shows goes to the phone as the island's A2UI surface: a Pill saying it, one」
// 「[Opus 5.5] Approval with what it is about, and each press an option marked by what it does.」
func TestWhatWaitsGoesToThePhoneAsAnA2UISurface(t *testing.T) {
	due := time.Unix(1_795_000_000, 0)
	shown := waitsShown{
		Says: "2 wait", Preview: "Alder: one\nHazel: two", Due: float64(due.Unix()),
		Segments: []waitsSegment{{Name: "build", State: checkDone}},
		Presses: []waitsPress{
			{Says: "send now", Does: "approve", Then: "sent", Path: "/api/collected/release", Sent: map[string]string{"to": "did:key:zA"}},
			{Says: "delay", Does: "delay", Then: "delayed", Path: "/api/collected/later", Sent: map[string]string{"to": "did:key:zA"}},
			{Says: "cancel", Does: "cancel", Then: "canceled", Path: "/api/collected/cancel", Sent: map[string]string{"to": "did:key:zA"}, Armed: true},
		},
	}
	raw, err := json.Marshal(islandShown{Waits: "collected/did:key:zA", Shown: shown})
	require.NoError(t, err)
	var state struct {
		A2UI []struct {
			Version       string `json:"version"`
			CreateSurface struct {
				SurfaceID  string           `json:"surfaceId"`
				CatalogID  string           `json:"catalogId"`
				Metadata   map[string]any   `json:"metadata"`
				DataModel  map[string]any   `json:"dataModel"`
				Components []map[string]any `json:"components"`
			} `json:"createSurface"`
		} `json:"a2ui"`
	}
	require.NoError(t, json.Unmarshal(raw, &state))
	require.Len(t, state.A2UI, 1)
	created := state.A2UI[0].CreateSurface
	assert.Equal(t, "1.0", state.A2UI[0].Version)
	assert.Equal(t, "collected/did:key:zA", created.SurfaceID)
	assert.Equal(t, elementsCatalog, created.CatalogID)
	assert.Equal(t, "2 wait", created.DataModel["title"])
	assert.InDelta(t, float64(due.Unix()), created.Metadata["due"], 0)
	require.Len(t, created.Components, 2)
	assert.Equal(t, "Pill", created.Components[0]["component"])
	approval := created.Components[1]
	assert.Equal(t, "Approval", approval["component"])
	assert.Equal(t, "Alder: one\nHazel: two", approval["says"])
	options, _ := approval["options"].([]any)
	require.Len(t, options, 3)
	assert.Equal(t, map[string]any{"label": "send now", "means": "yes"}, options[0])
	assert.Equal(t, map[string]any{"label": "delay", "mark": "later"}, options[1])
	assert.Equal(t, map[string]any{"label": "cancel", "means": "no"}, options[2])
	assert.Less(t, len(raw), 4096, "Apple carries a Live Activity's state up to 4 KB")
}

// 「[Opus 5.5] pressed is the action an island sends for option, of a surface whose presses ask path.」
func pressed(option, path string) []byte {
	raw, _ := json.Marshal(map[string]any{"version": "1.0", "action": map[string]any{
		"name": "decided", "surfaceId": "collected/did:key:zA", "sourceComponentId": "waits",
		"timestamp": "2026-11-29T00:00:00Z",
		"context": map[string]any{
			"waits":   "collected/did:key:zA",
			"presses": map[string]any{"cancel": map[string]any{"path": path, "sent": map[string]string{"to": "did:key:zA"}, "then": "canceled"}},
			"stands":  map[string]any{"option": option, "says": option},
		},
	}})
	return raw
}

// 「[Opus 5.5] A press is carried to the path and body the node said for it, and what that path answers is」
// 「[Opus 5.5] the island's answer.」
func TestAPressIsCarriedToWhatItNames(t *testing.T) {
	srv := servedForTest(t)
	var asked []byte
	srv.answer("/api/test/cancel", func(w http.ResponseWriter, r *http.Request) {
		asked, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"canceled":true}`))
	})
	require.NoError(t, srv.open())

	w := httptest.NewRecorder()
	srv.served.ServeHTTP(w, httptest.NewRequest(http.MethodPost, phonesActionPath, bytes.NewReader(pressed("cancel", "/api/test/cancel"))))
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"canceled":true}`, w.Body.String())
	assert.JSONEq(t, `{"to":"did:key:zA"}`, string(asked))
}

// "i want A2UI typed sacred error throught the call chain from where it starts to whre it ends"
// 「[Opus 5.5] What the path answers when it does not do it is received and passed on with the node's line:」
// 「[Opus 5.5] the island gets the path's own Error whole, with the node's line on its trace.」
func TestAPressNotDoneIsAnsweredWithTheWholeError(t *testing.T) {
	srv := servedForTest(t)
	srv.answer("/api/test/cancel", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusConflict, "nothing waits for did:key:zA")
	})
	require.NoError(t, srv.open())

	w := httptest.NewRecorder()
	srv.served.ServeHTTP(w, httptest.NewRequest(http.MethodPost, phonesActionPath, bytes.NewReader(pressed("cancel", "/api/test/cancel"))))
	assert.Equal(t, http.StatusConflict, w.Code)
	var got errors.Error
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got), w.Body.String())
	// 「[Opus 5.5] The path answers with its own Error, and the press passes it on as it came.」
	assert.Equal(t, "nothing waits for did:key:zA", got.Title(), "the path's own Error is not what the press answered with")
	assert.Equal(t, errors.Warn, got.Severity(), "a refusal is what a person is told")
	assert.Equal(t, []string{"the node took the island's cancel on collected/did:key:zA, and /api/test/cancel did not do it"}, got.Trace())
}

// 「[Opus 5.5] A press of an option the node did not say, or naming no path of the node's, is refused as the」
// 「[Opus 5.5] node's own Error with A2UI's code, and nothing is asked.」
func TestAPressTheNodeDidNotSayIsRefusedWhole(t *testing.T) {
	srv := servedForTest(t)
	for _, tc := range []struct{ name, option, path string }{
		{"an option not said", "merge", "/api/test/cancel"},
		{"outside the API", "cancel", "/auth/logout"},
		{"this path again", "cancel", phonesActionPath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			srv.served.ServeHTTP(w, httptest.NewRequest(http.MethodPost, phonesActionPath, bytes.NewReader(pressed(tc.option, tc.path))))
			assert.Equal(t, http.StatusBadRequest, w.Code)
			var got errors.Error
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got), w.Body.String())
			code, coded := got.Code()
			require.True(t, coded, "a refused press carries no code")
			assert.Equal(t, errors.Code{Domain: a2uiDomain, Reason: "VALIDATION_FAILED"}, code)
		})
	}
}
