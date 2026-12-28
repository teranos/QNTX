package server

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/internal/access"
	qntxtest "github.com/teranos/QNTX/internal/testing"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
	"github.com/teranos/QNTX/server/subsystem"
	"google.golang.org/protobuf/encoding/protojson"
)

// 「[Opus 5.6] groundsNode is a node that holds the session s-1 itself, and whose peer K serves」
// 「[Opus 5.6] the ground namespace: how to ask it as ROOT, and what K was asked.」
func groundsNode(t *testing.T, answers http.HandlerFunc) (ask func(query string) *httptest.ResponseRecorder, asked *[]*url.URL) {
	t.Helper()
	asked = &[]*url.URL{}
	k := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*asked = append(*asked, r.URL)
		if r.URL.Path != groundTranscriptsPath {
			http.NotFound(w, r)
			return
		}
		assert.Contains(t, r.Header.Get("Authorization"), "Signed ", "K was not asked as the person")
		answers(w, r)
	}))
	t.Cleanup(k.Close)
	key := ed25519.NewKeyFromSeed(append(make([]byte, ed25519.SeedSize-1), 42))
	did := access.EncodeDIDKey(key.Public().(ed25519.PublicKey))

	namedNode(t)
	srv, tokens := pluginServingServer(t, "fake")
	keyedNode(srv)
	store, db := qntxtest.CreateTestStore(t)
	for _, as := range aSession(time.Date(2026, 10, 1, 22, 0, 0, 0, time.UTC)) {
		require.NoError(t, store.CreateAttestation(as))
	}
	srv.held = servingOne(db, store)
	require.NoError(t, srv.authHandler.DeclarePeer("K", did, []string{groundNamespace, "brandon"}, k.URL, k.URL))
	return func(query string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.served.ServeHTTP(w, asBearer(http.MethodGet, "/api/transcripts"+query, tokens[auth.LevelRoot]))
		return w
	}, asked
}

// 「[Opus 5.6] holding is K answering these sessions.」
func holding(t *testing.T, sessions ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		answer := &protocol.Transcripts{}
		for _, session := range sessions {
			answer.Transcripts = append(answer.Transcripts, &protocol.Transcript{Session: session})
		}
		body, err := answerJSON(answer)
		require.NoError(t, err)
		_, err = w.Write(body)
		require.NoError(t, err)
	}
}

func sessionsRead(t *testing.T, w *httptest.ResponseRecorder) []string {
	t.Helper()
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	read := &protocol.Transcripts{}
	require.NoError(t, protojson.Unmarshal(w.Body.Bytes(), read))
	sessions := []string{}
	for _, held := range read.GetTranscripts() {
		sessions = append(sessions, held.GetSession())
	}
	return sessions
}

// "and can we yet read agent transcripts by agent name? and not just id ?"
//
// 「[Opus 5.6] A name, and the newest, are answered by the node that serves the ground namespace,」
// 「[Opus 5.6] and never by what this node still holds.」
func TestATranscriptIsReadByNameFromTheGroundNamespace(t *testing.T) {
	ask, asked := groundsNode(t, holding(t, "s-natsu"))
	assert.Equal(t, []string{"s-natsu"}, sessionsRead(t, ask("?name=Natsu")))
	assert.Equal(t, []string{"s-natsu"}, sessionsRead(t, ask("?limit=1")))
	require.Len(t, *asked, 2)
	assert.Equal(t, "Natsu", (*asked)[0].Query().Get("name"))
	assert.Equal(t, "1", (*asked)[1].Query().Get("limit"))

	ask, _ = groundsNode(t, holding(t))
	assert.Empty(t, sessionsRead(t, ask("")), "s-1 is this node's own, and is not the newest of the ground namespace")
}

// 「[Opus 5.6] One session by its id is the ground namespace's when it holds it, and this node's own when it does not.」
func TestASessionTheGroundNamespaceDoesNotHoldIsReadHere(t *testing.T) {
	ask, asked := groundsNode(t, holding(t))
	assert.Equal(t, []string{"s-1"}, sessionsRead(t, ask("?session=s-1")))
	require.Len(t, *asked, 1)
	assert.Equal(t, "s-1", (*asked)[0].Query().Get("session"), "the ground namespace is asked first")
}

// 「[Opus 5.6] What K refuses is refused here as K said it: the kind of no, the param, the words.」
func TestWhatTheGroundNamespaceRefusesIsRefusedInItsWords(t *testing.T) {
	refusal := &protocol.Refusal{Why: sigil.Invalid, Param: "name", Says: "no session ground streamed was given the name Nobody"}
	ask, _ := groundsNode(t, func(w http.ResponseWriter, _ *http.Request) {
		writeRefusal(w, "transcripts", refusal, sigil.Status(refusal))
	})
	w := ask("?name=Nobody")
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	var said struct {
		Title string `json:"title"`
		Path  string `json:"path"`
		Code  struct {
			Reason string `json:"reason"`
		} `json:"code"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &said))
	assert.Equal(t, refusal.GetSays(), said.Title)
	assert.Equal(t, "/name", said.Path)
	assert.Equal(t, sigil.Invalid, said.Code.Reason)
}

// 「[Opus 5.6] An answer that is no Error is not read as one, and not dropped.」
func TestAnAnswerThatIsNoErrorIsSaidWhole(t *testing.T) {
	ask, _ := groundsNode(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "the proxy is out", http.StatusBadGateway)
	})
	w := ask("?session=s-1")
	assert.Equal(t, http.StatusInternalServerError, w.Code, "a ground namespace that did not answer is not one that holds nothing")
	assert.Contains(t, w.Body.String(), "K/Ground answered 502: the proxy is out")
}

// 「[Opus 5.6] A node with no such peer refuses a name it cannot look up.」
func TestANameIsRefusedWhereNoPeerServesTheGroundNamespace(t *testing.T) {
	srv, tokens := pluginServingServer(t, "fake")
	w := httptest.NewRecorder()
	srv.served.ServeHTTP(w, asBearer(http.MethodGet, "/api/transcripts?name=Natsu", tokens[auth.LevelRoot]))
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Contains(t, w.Body.String(), "neither this node nor a peer of it serves you that")
}

// 「[Opus 5.6] keepsSessions is linkedForTest with the sigil the sessions of a namespace are read by. It」
// 「[Opus 5.6] says which namespace it was asked in.」
type keepsSessions struct {
	linkedForTest
	askedIn []string
}

func (k *keepsSessions) Declare() *protocol.Subsystem {
	declared := k.linkedForTest.Declare()
	declared.Signa = append(declared.Signa, &protocol.Signum{
		Name: sessionsSignumName, Description: "sessions, for a test", Sigils: []*protocol.Sigil{{
			Name:   sessionsTranscripts,
			Does:   "Reads sessions, for a test.",
			Takes:  []*protocol.Param{{Name: "session", Says: "Its id."}, {Name: "name", Says: "Its name."}, {Name: "limit", Kind: sigil.Count, Says: "How many."}},
			Answer: "protocol.Transcripts",
			Http:   &protocol.Endpoint{Method: http.MethodGet, Path: groundTranscriptsPath},
		}},
	})
	return declared
}

func (k *keepsSessions) Answers() map[string]map[string]sigil.Answer {
	answers := k.linkedForTest.Answers()
	answers[sessionsSignumName] = map[string]sigil.Answer{
		sessionsTranscripts: func(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
			in, err := k.host.NamespaceFor(ctx)
			if err != nil {
				return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
			}
			k.askedIn = append(k.askedIn, in)
			if sent["name"] == "Nobody" {
				return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "name", Says: "no session ground streamed was given the name Nobody"}
			}
			return &protocol.Transcripts{Transcripts: []*protocol.Transcript{{Session: "s-natsu"}}}, nil
		},
	}
	return answers
}

// "but i dont want nodes to matter"
//
// 「[Opus 5.6] The node that keeps the sessions itself answers them by name as every other node does, from」
// 「[Opus 5.6] the ground namespace, whichever the caller stands in. k refused a name asked of k: no peer」
// 「[Opus 5.6] of it serves that namespace, because k does.」
func TestTheNodeThatKeepsTheSessionsAnswersThemByNameToo(t *testing.T) {
	keeps := &keepsSessions{}
	require.NoError(t, subsystem.Register(keeps))
	t.Cleanup(func() { subsystem.Withdraw(linkedName) })
	namedNode(t)
	srv, tokens := pluginServingServer(t, "other")
	keyedNode(srv)
	keeps.host = linkedHost{s: srv}
	store, _ := createTestStore(t)
	in := gardens{store: map[string]*handed{groundNamespace: {AttestationStore: store}}, owner: map[string]string{}}
	srv.held.SetKnown(in)
	srv.held.SetOpener(in)
	ask := func(query string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.served.ServeHTTP(w, asBearer(http.MethodGet, "/api/transcripts"+query, tokens[auth.LevelRoot]))
		return w
	}

	assert.Equal(t, []string{"s-natsu"}, sessionsRead(t, ask("?name=Natsu")))
	assert.Equal(t, []string{"s-natsu"}, sessionsRead(t, ask("?limit=1")))
	assert.Equal(t, []string{groundNamespace, groundNamespace}, keeps.askedIn)

	w := ask("?name=Nobody")
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "no session ground streamed was given the name Nobody")
}
