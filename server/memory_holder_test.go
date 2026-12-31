package server

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/internal/access"
	"github.com/teranos/QNTX/internal/nodedid"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/sigil"
	"github.com/teranos/QNTX/server/subsystem"
)

// "but i dont want nodes to matter"

// 「[Opus 5.6] listsVaults is a linked subsystem that keeps one vault, at path.」
type listsVaults struct {
	linkedForTest
	name, path string
	// 「[Opus 5.6] setup is what still stands between the vault and its copy; more is every」
	// 「[Opus 5.6] other vault it keeps, by name.」
	setup string
	more  []string
}

func (v *listsVaults) Declare() *protocol.Subsystem {
	declared := v.linkedForTest.Declare()
	declared.Signa = append(declared.Signa, &protocol.Signum{
		Name: vaultSignumName, Description: "a vault, for a test",
		Sigils: []*protocol.Sigil{{
			Name: "list", Does: "Lists the vaults, for a test.", Answer: "protocol.Vaults",
			Http: &protocol.Endpoint{Method: http.MethodGet, Path: "/api/vault"},
		}, {
			Name: vaultNote, Does: "Reads a note, for a test.",
			Takes: []*protocol.Param{{Name: "name", Says: "The vault."}, {Name: "path", Says: "The note."}},
			Gives: []*protocol.Field{{Name: "text", Says: "What it says."}},
			Http:  &protocol.Endpoint{Method: http.MethodGet, Path: vaultPath + vaultNote},
		}},
	})
	return declared
}

func (v *listsVaults) Answers() map[string]map[string]sigil.Answer {
	answers := v.linkedForTest.Answers()
	answers[vaultSignumName] = map[string]sigil.Answer{"list": func(context.Context, sigil.Sent) (any, *protocol.Refusal) {
		vaults := []*protocol.Vault{{Name: v.name, Path: v.path, Setup: v.setup}}
		for _, name := range v.more {
			vaults = append(vaults, &protocol.Vault{Name: name, Path: v.path})
		}
		return &protocol.Vaults{Vaults: vaults}, nil
	}, vaultNote: func(_ context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
		return map[string]any{"text": v.name + " says " + sent["path"]}, nil
	}}
	return answers
}

// 「[Opus 5.6] clusterNode is a node of a cluster with its own key and its own store, served.」
type clusterNode struct {
	*QNTXServer
	did, url string
	asked    []string
	stop     func()
	primary  bool
	// 「[Opus 5.6] linked is the subsystem linked at it; nil is none.」
	linked subsystem.Subsystem
}

// 「[Opus 5.6] oneAnswers is held while a clusterNode answers: subsystems are the process's,」
// 「[Opus 5.6] and every node of a cluster is in this one. The primary links none.」
var oneAnswers sync.Mutex

func newClusterNode(t *testing.T, seed byte) *clusterNode { return newLinkedNode(t, seed, nil) }

// 「[Opus 5.6] newLinkedNode is a clusterNode with linked at it from its start, so the node」
// 「[Opus 5.6] answers where that says it does.」
func newLinkedNode(t *testing.T, seed byte, linked subsystem.Subsystem) *clusterNode {
	t.Helper()
	if linked != nil {
		require.NoError(t, subsystem.Register(linked))
		defer subsystem.Withdraw(linkedName)
	}
	srv, _ := pluginServingServer(t, "fake")
	storing := rootKnowingServer(t)
	srv.held, srv.nodeDB = storing.held, storing.nodeDB
	key := ed25519.NewKeyFromSeed(append(make([]byte, ed25519.SeedSize-1), seed))
	public := key.Public().(ed25519.PublicKey)
	node := &clusterNode{QNTXServer: srv, linked: linked, did: access.EncodeDIDKey(public)}
	srv.nodeDID = &nodedid.Handler{DID: node.did, PublicKey: public, PrivateKey: key}
	srv.authHandler.SetNodeKey(key)
	served := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 「[Opus 5.6] A peer asks its primary for its key while it answers.」
		if !node.primary {
			oneAnswers.Lock()
			defer oneAnswers.Unlock()
		}
		// 「[Opus 5.6] A card is read by whoever comes by. What is asked of the node is not that.」
		if r.URL.Path != agentCardPath {
			node.asked = append(node.asked, r.Method+" "+r.URL.Path)
		}
		// 「[Opus 5.6] Subsystems are the process's, and both nodes are in this one: a vault」
		// 「[Opus 5.6] is linked while the node that keeps it answers.」
		if node.linked != nil {
			assert.NoError(t, subsystem.Register(node.linked))
			defer subsystem.Withdraw(linkedName)
		}
		srv.served.ServeHTTP(w, r)
	}))
	t.Cleanup(served.Close)
	node.url, node.stop = served.URL, served.Close
	return node
}

// 「[Opus 5.6] clusterOf is a node people log in at, and peers of it that admit whom it」
// 「[Opus 5.6] carries and nobody else's word.」
func clusterOf(t *testing.T, peers ...string) (primary *clusterNode, named map[string]*clusterNode) {
	t.Helper()
	namedNode(t)
	primary, named = newClusterNode(t, 7), map[string]*clusterNode{}
	primary.primary = true
	for i, name := range peers {
		named[name] = newClusterNode(t, byte(40+i))
		joins(t, primary, name, named[name])
	}
	return primary, named
}

func joins(t *testing.T, primary *clusterNode, name string, peer *clusterNode) {
	t.Helper()
	require.NoError(t, peer.authHandler.SetPrimary(primary.url))
	require.NoError(t, primary.authHandler.DeclarePeer(name, peer.did, []string{strings.ToLower(name)}, peer.url, peer.url))
}

func keepingVault(t *testing.T, node *clusterNode, name string) string {
	t.Helper()
	vault := &listsVaults{name: name, path: t.TempDir()}
	node.linked = vault
	return vault.path
}

// "make K announce itself"
//
// 「[Opus 5.6] Nobody says where memory is kept. The node that keeps a vault says so on its」
// 「[Opus 5.6] card, and each memory asked of another node is listed, read, written and」
// 「[Opus 5.6] forgotten there.」
func TestMemoryIsAnsweredByTheNodeThatKeepsIt(t *testing.T) {
	primary, peers := clusterOf(t, "Barn", "Harbour")
	vault := keepingVault(t, peers["Harbour"], "abcd")

	got, refused := askMemory(t, primary.QNTXServer, asRoot(), "stores", sigil.Sent{})
	require.Nil(t, refused, refused.GetSays())
	assert.Equal(t, []string{"abcd", memoryPlace}, []string{got.(*protocol.MemoryStores).GetVault(), got.(*protocol.MemoryStores).GetPlace()})

	_, refused = askMemory(t, primary.QNTXServer, asRoot(), "write", sigil.Sent{"store": "Birch", "memory": "the pond", "text": "The pond is drained in March."})
	require.Nil(t, refused, refused.GetSays())
	onDisk, err := os.ReadFile(filepath.Join(vault, memoryPlace, "Birch", "the pond.md"))
	require.NoError(t, err, "the memory is not in the vault of the node that keeps it")
	assert.Equal(t, "The pond is drained in March.", string(onDisk), "a person's words were changed on the way")

	got, refused = askMemory(t, primary.QNTXServer, asRoot(), "read", sigil.Sent{"store": "Birch", "memory": "the pond"})
	require.Nil(t, refused, refused.GetSays())
	assert.Equal(t, "The pond is drained in March.", got.(*protocol.Memory).GetText())

	got, refused = askMemory(t, primary.QNTXServer, asRoot(), "list", sigil.Sent{"store": "Birch"})
	require.Nil(t, refused, refused.GetSays())
	require.Len(t, got.(*protocol.Memories).GetMemories(), 1)

	_, refused = askMemory(t, primary.QNTXServer, asRoot(), "write", sigil.Sent{"store": "Hazel", "memory": "frost", "text": "Cover the beds."})
	require.Nil(t, refused, refused.GetSays())
	got, refused = askMemory(t, primary.QNTXServer, asRoot(), "merge", sigil.Sent{"store": "Birch", "from": "Hazel"})
	require.Nil(t, refused, refused.GetSays())
	require.Len(t, got.(*protocol.Memories).GetMemories(), 2)

	got, refused = askMemory(t, primary.QNTXServer, asRoot(), "forget", sigil.Sent{"store": "Birch", "memory": "the pond"})
	require.Nil(t, refused, refused.GetSays())
	assert.Len(t, got.(*protocol.Memories).GetMemories(), 1)

	_, refused = askMemory(t, primary.QNTXServer, asRoot(), "read", sigil.Sent{"store": "Birch", "memory": "the pond"})
	require.NotNil(t, refused)
	assert.Equal(t, []string{sigil.NotFound, "memory"}, []string{refused.GetWhy(), refused.GetParam()})
	assert.Equal(t, "Birch holds no memory named the pond", refused.GetSays())

	assert.Empty(t, peers["Barn"].asked, "a node that keeps no memory was asked for one")
}

// 「[Opus 5.6] What an agent writes stands in its own quotation where memory is kept too,」
// 「[Opus 5.6] where the request is the person's and nothing says an agent wrote it.」
func TestAnAgentsMemoryStandsInItsOwnQuotationAtAnotherNode(t *testing.T) {
	primary, peers := clusterOf(t, "Harbour")
	vault := keepingVault(t, peers["Harbour"], "abcd")

	_, refused := askMemory(t, primary.QNTXServer, asBirch(t, primary.QNTXServer), "write", sigil.Sent{"store": "Birch", "memory": "frost", "text": "Beds are covered."})
	require.Nil(t, refused, refused.GetSays())
	onDisk, err := os.ReadFile(filepath.Join(vault, memoryPlace, "Birch", "frost.md"))
	require.NoError(t, err)
	assert.Equal(t, "「[Birch] Beds are covered.」\n", string(onDisk))
}

// 「[Opus 5.6] The gate of the node that keeps memory is asked: whoever is not carried by」
// 「[Opus 5.6] its primary is refused there.」
func TestTheNodeThatKeepsMemoryAdmitsOnlyWhomItsPrimaryCarries(t *testing.T) {
	_, peers := clusterOf(t, "Harbour")
	keepingVault(t, peers["Harbour"], "abcd")

	stranger := newClusterNode(t, 90)
	require.NoError(t, stranger.authHandler.DeclarePeer("Harbour", peers["Harbour"].did, []string{"garden"}, peers["Harbour"].url, peers["Harbour"].url))
	_, refused := askMemory(t, stranger.QNTXServer, asRoot(), "stores", sigil.Sent{})
	require.NotNil(t, refused, "a node that is not the primary was let in")
	assert.Equal(t, []string{"GET /api/memory"}, peers["Harbour"].asked, "its gate was not asked")
}

// 「[Opus 5.6] A place somebody chose is where memory is kept from then on: it is said of」
// 「[Opus 5.6] the vault, and the node that keeps it is found by its card.」
func TestMemoryIsKeptAtThePlaceSaid(t *testing.T) {
	primary, peers := clusterOf(t, "Barn", "Harbour")
	keepingVault(t, peers["Harbour"], "abcd")
	for range 2 {
		got, refused := askMemory(t, primary.QNTXServer, asRoot(), "keep", sigil.Sent{"name": "abcd", "place": "Minds"})
		require.Nil(t, refused, refused.GetSays())
		assert.Equal(t, "Minds", got.(*protocol.MemoryStores).GetPlace())
	}
	got, refused := askMemory(t, primary.QNTXServer, asRoot(), "stores", sigil.Sent{})
	require.Nil(t, refused, refused.GetSays())
	assert.Equal(t, "Minds", got.(*protocol.MemoryStores).GetPlace())
	assert.Empty(t, peers["Barn"].asked)

	_, refused = askMemory(t, primary.QNTXServer, asRoot(), "keep", sigil.Sent{"name": "efgh", "place": "Minds"})
	require.NotNil(t, refused)
	assert.Contains(t, refused.GetSays(), "Harbour: ", "which node was asked is not said")
}

// 「[Opus 5.6] Of two vaults none is picked, so the node says it keeps no memory until」
// 「[Opus 5.6] somebody says which, at the node people log in at.」
func TestMemoryOfANodeWithTwoVaultsIsKeptInTheOneSaid(t *testing.T) {
	primary, peers := clusterOf(t, "Harbour")
	peers["Harbour"].linked = &listsVaults{name: "abcd", path: t.TempDir(), more: []string{"efgh"}}
	_, refused := askMemory(t, primary.QNTXServer, asRoot(), "stores", sigil.Sent{})
	require.NotNil(t, refused)
	assert.Equal(t, sigil.NotFound, refused.GetWhy())

	_, refused = askMemory(t, primary.QNTXServer, asRoot(), "keep", sigil.Sent{"name": "efgh", "place": "Minds"})
	require.Nil(t, refused, refused.GetSays())
	primary.hearCards(t.Context(), primary.authHandler)
	got, refused := askMemory(t, primary.QNTXServer, asRoot(), "stores", sigil.Sent{})
	require.Nil(t, refused, refused.GetSays())
	assert.Equal(t, "efgh", got.(*protocol.MemoryStores).GetVault())
}

// 「[Opus 5.6] Two nodes that say they keep memory are both named, and neither is asked.」
func TestMemoryKeptByTwoIsRefused(t *testing.T) {
	primary, peers := clusterOf(t, "Barn", "Harbour")
	keepingVault(t, peers["Barn"], "abcd")
	keepingVault(t, peers["Harbour"], "efgh")

	_, refused := askMemory(t, primary.QNTXServer, asRoot(), "stores", sigil.Sent{})
	require.NotNil(t, refused)
	assert.Contains(t, refused.GetSays(), "Barn and Harbour")
	assert.Empty(t, peers["Barn"].asked)
	assert.Empty(t, peers["Harbour"].asked)
}

// 「[Opus 5.6] A cluster no node of which keeps memory says so, and names each node it did」
// 「[Opus 5.6] not hear: that one may keep it. A vault whose copy is not there keeps none.」
func TestMemoryKeptNowhereInTheClusterIsSaid(t *testing.T) {
	primary, peers := clusterOf(t, "Harbour")
	peers["Harbour"].linked = &listsVaults{name: "abcd", setup: "the copy is not on the box"}
	_, refused := askMemory(t, primary.QNTXServer, asRoot(), "list", sigil.Sent{"store": "Birch"})
	require.NotNil(t, refused)
	assert.Equal(t, sigil.NotFound, refused.GetWhy())
	assert.Contains(t, refused.GetSays(), "no node says it keeps memory")
	assert.NotContains(t, refused.GetSays(), "not heard")

	away := newClusterNode(t, 60)
	require.NoError(t, primary.authHandler.DeclarePeer("Mill", away.did, []string{"mill"}, "http://127.0.0.1:1", "http://127.0.0.1:1"))
	primary.hearCards(t.Context(), primary.authHandler)
	_, refused = askMemory(t, primary.QNTXServer, asRoot(), "list", sigil.Sent{"store": "Birch"})
	require.NotNil(t, refused)
	assert.Contains(t, refused.GetSays(), "not heard: Mill (")
}

// 「[Opus 5.6] The node that keeps memory may start after the one people log in at: its card」
// 「[Opus 5.6] is heard when somebody asks, and not only when the cards are read next.」
func TestANodeThatBeginsToKeepMemoryIsHeardWhenAsked(t *testing.T) {
	primary, peers := clusterOf(t, "Harbour")
	primary.hearCards(t.Context(), primary.authHandler)
	keepingVault(t, peers["Harbour"], "abcd")
	_, refused := askMemory(t, primary.QNTXServer, asRoot(), "stores", sigil.Sent{})
	require.NotNil(t, refused, "the cards are read once for everybody who asks at once")

	primary.cards.at = time.Now().Add(-hearAgainAfter)
	_, refused = askMemory(t, primary.QNTXServer, asRoot(), "stores", sigil.Sent{})
	require.Nil(t, refused, refused.GetSays())
}

// 「[Opus 5.6] What a node said it keeps stands while it does not answer: memory is refused」
// 「[Opus 5.6] as not answered there, and not as kept nowhere.」
func TestANodeThatIsAwayStillKeepsMemory(t *testing.T) {
	primary, peers := clusterOf(t, "Harbour")
	keepingVault(t, peers["Harbour"], "abcd")
	require.Empty(t, primary.hearCards(t.Context(), primary.authHandler))
	peers["Harbour"].stop()
	require.Len(t, primary.hearCards(t.Context(), primary.authHandler), 1)
	_, refused := askMemory(t, primary.QNTXServer, asRoot(), "stores", sigil.Sent{})
	require.NotNil(t, refused)
	assert.Contains(t, refused.GetSays(), "Harbour was asked about memory and did not answer")
}

// 「[Opus 5.6] What was carried to a node is answered there: a node that hears another say」
// 「[Opus 5.6] it keeps memory does not send on what its primary sent it.」
func TestAMemoryAskedOfTheNodeThatKeepsItIsNotSentOn(t *testing.T) {
	primary, peers := clusterOf(t, "Harbour")
	harbour := peers["Harbour"]
	keepingVault(t, harbour, "abcd")
	require.Empty(t, primary.hearCards(t.Context(), primary.authHandler))
	harbour.linked = nil
	require.NoError(t, harbour.authHandler.DeclarePeer("Garden", primary.did, []string{"garden"}, primary.url, primary.url))
	harbour.cards.said = map[string]saidOnCard{primary.did: {name: "Garden", keeps: []string{keepsMemory}}}

	_, refused := askMemory(t, primary.QNTXServer, asRoot(), "stores", sigil.Sent{})
	require.NotNil(t, refused)
	assert.Contains(t, refused.GetSays(), "the card of Harbour says it keeps memory, and asked for it, it says: ")
	assert.NotContains(t, primary.asked, "GET /api/memory", "the question came back")
}

// "transcripts are also like same story, same idea"
//
// 「[Opus 5.6] Notes and transcripts are found by the card too: am.toml names no node that」
// 「[Opus 5.6] serves the ground namespace here.」
func TestNotesAndTranscriptsAreFoundByTheCardOfTheNodeThatKeepsThem(t *testing.T) {
	primary, _ := clusterOf(t)
	sessions := &keepsSessions{}
	barn := newLinkedNode(t, 40, sessions)
	sessions.host = linkedHost{s: barn.QNTXServer}
	harbour := newLinkedNode(t, 41, &listsVaults{name: "abcd", path: t.TempDir()})
	joins(t, primary, "Barn", barn)
	joins(t, primary, "Harbour", harbour)
	store, _ := createTestStore(t)
	in := gardens{store: map[string]*handed{groundNamespace: {AttestationStore: store}}, owner: map[string]string{}}
	barn.held.SetKnown(in)
	barn.held.SetOpener(in)
	require.Empty(t, primary.hearCards(t.Context(), primary.authHandler))
	ask := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		primary.served.ServeHTTP(w, asBearer(http.MethodGet, path, "qntx_roots_connector_"+t.Name()))
		return w
	}

	w := ask("/api/notes/read?note=SPEC")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"text":"abcd says SPEC"}`, w.Body.String())

	assert.Equal(t, []string{"s-natsu"}, sessionsRead(t, ask("/api/transcripts?name=Natsu")))
	assert.Equal(t, []string{groundNamespace}, sessions.askedIn)
	assert.Equal(t, []string{"GET " + groundTranscriptsPath}, barn.asked)
	assert.Equal(t, []string{"GET " + vaultPath + vaultNote}, harbour.asked)
}

// 「[Opus 5.6] A name that leaves the store is refused before any node is asked.」
func TestAMemoryOutsideItsStoreIsSentNowhere(t *testing.T) {
	primary, peers := clusterOf(t, "Harbour")
	keepingVault(t, peers["Harbour"], "abcd")
	for _, sent := range []sigil.Sent{{"store": "../abcd", "memory": "x"}, {"store": "Birch", "memory": ".."}} {
		_, refused := askMemory(t, primary.QNTXServer, asRoot(), "read", sent)
		require.NotNil(t, refused, "%v was read", sent)
		assert.Equal(t, sigil.Invalid, refused.GetWhy())
	}
	assert.Empty(t, peers["Harbour"].asked)
}

// 「[Opus 5.6] Over HTTP, as it is asked: the whole way in at one node and the whole way in」
// 「[Opus 5.6] at the other.」
func TestMemoryIsReadOverHTTPThroughBothGates(t *testing.T) {
	primary, peers := clusterOf(t, "Harbour")
	vault := keepingVault(t, peers["Harbour"], "abcd")
	require.NoError(t, os.MkdirAll(filepath.Join(vault, memoryPlace, "Birch"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(vault, memoryPlace, "Birch", "frost.md"), []byte("Cover the beds."), 0o644))

	w := httptest.NewRecorder()
	primary.served.ServeHTTP(w, asBearer(http.MethodGet, "/api/memory/Birch/frost", "qntx_roots_connector_"+t.Name()))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var memory struct{ Text string }
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &memory))
	assert.Equal(t, "Cover the beds.", memory.Text)

	w = httptest.NewRecorder()
	primary.served.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/memory/Birch/frost", nil))
	assert.Equal(t, http.StatusUnauthorized, w.Code, "nobody was let in")
}
