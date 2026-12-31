package server

import (
	"context"
	"crypto/ed25519"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/internal/access"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
	"github.com/teranos/QNTX/server/subsystem"
)

// 「[Opus 5.6] vaultsNode is a node whose peer K keeps the vault: how to ask it, and what K was asked.」
func vaultsNode(t *testing.T, answers http.HandlerFunc) (ask func(path string) *httptest.ResponseRecorder, asked *[]*url.URL) {
	t.Helper()
	asked = &[]*url.URL{}
	k := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*asked = append(*asked, r.URL)
		assert.Contains(t, r.Header.Get("Authorization"), "Signed ", "K was not asked as the person")
		answers(w, r)
	}))
	t.Cleanup(k.Close)
	key := ed25519.NewKeyFromSeed(append(make([]byte, ed25519.SeedSize-1), 43))
	did := access.EncodeDIDKey(key.Public().(ed25519.PublicKey))

	namedNode(t)
	srv, tokens := pluginServingServer(t, "fake")
	keyedNode(srv)
	require.NoError(t, srv.authHandler.DeclarePeer("K", did, []string{groundNamespace}, k.URL, k.URL))
	return func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.served.ServeHTTP(w, asBearer(http.MethodGet, path, tokens[auth.LevelRoot]))
		return w
	}, asked
}

// "read a note from obsidian,"
//
// "but i dont want nodes to matter"
//
// 「[Opus 5.6] Who asks names the note alone, and is answered by whichever node keeps the vault.」
func TestANoteIsReadWithoutNamingANode(t *testing.T) {
	ask, asked := vaultsNode(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == vaultPath+vaultNotes {
			_, _ = w.Write([]byte(`{"notes":["ramen/SPEC.md"]}`))
			return
		}
		_, _ = w.Write([]byte(`{"path":"ramen/SPEC.md","text":"# SPEC\n","modified":"2026-12-22T11:52:06Z"}`))
	})
	w := ask("/api/notes/read?note=spec")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"path":"ramen/SPEC.md","text":"# SPEC\n","modified":"2026-12-22T11:52:06Z"}`, w.Body.String())

	w = ask("/api/notes?place=ramen")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"notes":["ramen/SPEC.md"]}`, w.Body.String())

	require.Len(t, *asked, 2)
	assert.Equal(t, vaultPath+vaultNote, (*asked)[0].Path)
	assert.Equal(t, url.Values{"path": {"spec"}}, (*asked)[0].Query(), "a vault that was not named is not sent as an empty one")
	assert.Equal(t, url.Values{"place": {"ramen"}}, (*asked)[1].Query())
}

// 「[Opus 5.6] A refusal keeps its kind and its words, and points at what was sent here.」
func TestANoteRefusedThereIsRefusedInItsWords(t *testing.T) {
	refusal := &protocol.Refusal{Why: sigil.NotFound, Param: "path", Says: "the vault abcd has no note Nowhere"}
	ask, _ := vaultsNode(t, func(w http.ResponseWriter, _ *http.Request) {
		writeRefusal(w, "note", refusal, sigil.Status(refusal))
	})
	w := ask("/api/notes/read?note=Nowhere")
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), refusal.GetSays())
	assert.Contains(t, w.Body.String(), `"/note"`)
}

// 「[Opus 5.6] keepsVault is linkedForTest with the vault's two sigils a note is read by.」
type keepsVault struct {
	linkedForTest
	sent []sigil.Sent
}

func (k *keepsVault) Declare() *protocol.Subsystem {
	declared := k.linkedForTest.Declare()
	read := func(name string) *protocol.Sigil {
		return &protocol.Sigil{
			Name:  name,
			Does:  "Reads the vault, for a test.",
			Takes: []*protocol.Param{{Name: "name", Says: "The vault."}, {Name: "path", Says: "The note."}, {Name: "place", Says: "The folder."}},
			Gives: []*protocol.Field{{Name: "text", Says: "What it says."}},
			Http:  &protocol.Endpoint{Method: http.MethodGet, Path: vaultPath + name},
		}
	}
	declared.Signa = append(declared.Signa, &protocol.Signum{
		Name: vaultSignumName, Description: "a vault, for a test", Sigils: []*protocol.Sigil{read(vaultNote), read(vaultNotes)},
	})
	return declared
}

func (k *keepsVault) Answers() map[string]map[string]sigil.Answer {
	answers := k.linkedForTest.Answers()
	answers[vaultSignumName] = map[string]sigil.Answer{
		vaultNote: func(_ context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
			k.sent = append(k.sent, sent)
			if sent["path"] == "Nowhere" {
				return nil, &protocol.Refusal{Why: sigil.NotFound, Param: "path", Says: "the vault has no note Nowhere"}
			}
			return map[string]any{"text": "# SPEC"}, nil
		},
		vaultNotes: func(context.Context, sigil.Sent) (any, *protocol.Refusal) {
			return map[string]any{"notes": []any{"ramen/SPEC.md"}}, nil
		},
	}
	return answers
}

// "but i dont want nodes to matter"
//
// 「[Opus 5.6] The node that keeps the vault starts, and answers its notes by the same name every other」
// 「[Opus 5.6] node does. The tablet grants /api/notes on each of them, and a node that did not answer」
// 「[Opus 5.6] there did not start.」
func TestTheNodeThatKeepsTheVaultAnswersNotesToo(t *testing.T) {
	keeps := &keepsVault{}
	require.NoError(t, subsystem.Register(keeps))
	t.Cleanup(func() { subsystem.Withdraw(linkedName) })
	srv, tokens := pluginServingServer(t, "other")
	ask := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.served.ServeHTTP(w, asBearer(http.MethodGet, path, tokens[auth.LevelRoot]))
		return w
	}

	w := ask("/api/notes/read?note=spec")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"text":"# SPEC"}`, w.Body.String())
	assert.Equal(t, "spec", keeps.sent[0]["path"])

	w = ask("/api/notes")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"notes":["ramen/SPEC.md"]}`, w.Body.String())

	w = ask("/api/notes/read?note=Nowhere")
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"/note"`)
}

// "I NEED TO BE ABLE TO EDIT SYSTEM PROMPTS IN MY OBSIDIAN"
//
// 「the copy on disk is a month old」: a note am.toml names is read from the
// 「[Opus 5.5] vault at every turn, as the node itself, so what was written in it last is」
// 「[Opus 5.5] what the Node Agent is told; a note not read is said, not passed over.」
func TestTheNodeAgentIsToldWhatItsNoteSaysNow(t *testing.T) {
	says := "Answer in Dutch."
	asked := []*url.URL{}
	k := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL)
		assert.Contains(t, r.Header.Get("Authorization"), "Signed ", "K was not asked as the node")
		if says == "" {
			refusal := &protocol.Refusal{Why: sigil.NotFound, Param: "path", Says: "the vault abcd has no note abcd/node/NODE-AGENT.md"}
			writeRefusal(w, "note", refusal, sigil.Status(refusal))
			return
		}
		_, _ = w.Write([]byte(`{"path":"abcd/node/NODE-AGENT.md","text":"` + says + `\n","modified":"2026-11-30T15:22:28Z"}`))
	}))
	t.Cleanup(k.Close)
	key := ed25519.NewKeyFromSeed(append(make([]byte, ed25519.SeedSize-1), 43))
	namedNode(t)
	srv, _ := pluginServingServer(t, "fake")
	keyedNode(srv)
	require.NoError(t, srv.authHandler.DeclarePeer("K", access.EncodeDIDKey(key.Public().(ed25519.PublicKey)), []string{groundNamespace}, k.URL, k.URL))

	agent := &rootAgent{did: "did:key:z6MkAgent", namespace: auth.NamespaceSystem, instructions: "abcd/node/NODE-AGENT.md", readNote: srv.nodesNote}
	assert.Contains(t, agent.isSaidToBe(), "Answer in Dutch.")
	assert.Contains(t, agent.isSaidToBe(), "from abcd/node/NODE-AGENT.md:")

	says = "Answer in Frisian."
	told := agent.isSaidToBe()
	assert.Contains(t, told, "Answer in Frisian.")
	assert.NotContains(t, told, "Answer in Dutch.", "what the note said before is still told")

	says = ""
	told = agent.isSaidToBe()
	assert.Contains(t, told, "could not be read")
	assert.Contains(t, told, "has no note abcd/node/NODE-AGENT.md")

	require.NotEmpty(t, asked)
	assert.Equal(t, vaultPath+vaultNote, asked[0].Path)
	assert.Equal(t, url.Values{"path": {"abcd/node/NODE-AGENT.md"}}, asked[0].Query())
}

// 「[Opus 5.5] A note named where no vault is read is said, not passed over.」
func TestANoteNamedWithNoVaultIsSaid(t *testing.T) {
	agent := &rootAgent{did: "did:key:z6MkAgent", namespace: auth.NamespaceSystem, instructions: "abcd/node/NODE-AGENT.md"}
	told := agent.isSaidToBe()
	assert.Contains(t, told, "could not be read")
	assert.Contains(t, told, "reads no vault")
}

// "I NEED TO BE ABLE TO EDIT SYSTEM PROMPTS IN MY OBSIDIAN"
//
// 「[Opus 5.6] The node that keeps the vault lets in only whom its primary carries, and a」
// 「[Opus 5.6] node that carries itself is nobody it knows. Here both are nodes with their own」
// 「[Opus 5.6] keys, so the note is read through the real gate or not at all.」
func TestTheNodeThatKeepsTheVaultLetsTheNodeAgentsNoteBeRead(t *testing.T) {
	primary, _ := clusterOf(t)
	harbour := newLinkedNode(t, 41, &listsVaults{name: "abcd", path: t.TempDir()})
	joins(t, primary, "Harbour", harbour)
	require.Empty(t, primary.hearCards(t.Context(), primary.authHandler))

	agent := &rootAgent{did: "did:key:z6MkAgent", namespace: auth.NamespaceSystem, instructions: "NODE-AGENT.md", readNote: primary.nodesNote}
	assert.Contains(t, agent.isSaidToBe(), "abcd says NODE-AGENT.md")
	assert.Equal(t, []string{"GET " + vaultPath + vaultNote}, harbour.asked)
}
