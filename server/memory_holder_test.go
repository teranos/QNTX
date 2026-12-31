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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/ats/ucan"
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
}

func (v *listsVaults) Declare() *protocol.Subsystem {
	declared := v.linkedForTest.Declare()
	declared.Signa = append(declared.Signa, &protocol.Signum{
		Name: vaultSignumName, Description: "a vault, for a test",
		Sigils: []*protocol.Sigil{{
			Name: "list", Does: "Lists the vaults, for a test.", Answer: "protocol.Vaults",
			Http: &protocol.Endpoint{Method: http.MethodGet, Path: "/api/vault"},
		}},
	})
	return declared
}

func (v *listsVaults) Answers() map[string]map[string]sigil.Answer {
	answers := v.linkedForTest.Answers()
	answers[vaultSignumName] = map[string]sigil.Answer{"list": func(context.Context, sigil.Sent) (any, *protocol.Refusal) {
		return &protocol.Vaults{Vaults: []*protocol.Vault{{Name: v.name, Path: v.path}}}, nil
	}}
	return answers
}

// 「[Opus 5.6] clusterNode is a node of a cluster with its own key and its own store, served.」
type clusterNode struct {
	*QNTXServer
	did, url string
	asked    []string
	// 「[Opus 5.6] vault is the vault it keeps; nil keeps none.」
	vault *listsVaults
}

func newClusterNode(t *testing.T, seed byte) *clusterNode {
	t.Helper()
	srv, _ := pluginServingServer(t, "fake")
	storing := rootKnowingServer(t)
	srv.held, srv.nodeDB = storing.held, storing.nodeDB
	key := ed25519.NewKeyFromSeed(append(make([]byte, ed25519.SeedSize-1), seed))
	public := key.Public().(ed25519.PublicKey)
	node := &clusterNode{QNTXServer: srv, did: access.EncodeDIDKey(public)}
	srv.nodeDID = &nodedid.Handler{DID: node.did, PublicKey: public, PrivateKey: key}
	srv.authHandler.SetNodeKey(key)
	served := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		node.asked = append(node.asked, r.Method+" "+r.URL.Path)
		// 「[Opus 5.6] Subsystems are the process's, and both nodes are in this one: a vault」
		// 「[Opus 5.6] is linked while the node that keeps it answers.」
		if node.vault != nil {
			require.NoError(t, subsystem.Register(node.vault))
			defer subsystem.Withdraw(linkedName)
		}
		srv.served.ServeHTTP(w, r)
	}))
	t.Cleanup(served.Close)
	node.url = served.URL
	return node
}

// 「[Opus 5.6] clusterOf is a node people log in at, and peers of it that admit whom it」
// 「[Opus 5.6] carries and nobody else's word.」
func clusterOf(t *testing.T, peers ...string) (primary *clusterNode, named map[string]*clusterNode) {
	t.Helper()
	namedNode(t)
	primary, named = newClusterNode(t, 7), map[string]*clusterNode{}
	for i, name := range peers {
		peer := newClusterNode(t, byte(40+i))
		require.NoError(t, peer.authHandler.SetPrimary(primary.url))
		require.NoError(t, primary.authHandler.DeclarePeer(name, peer.did, []string{strings.ToLower(name)}, peer.url, peer.url))
		named[name] = peer
	}
	return primary, named
}

func keepingVault(t *testing.T, node *clusterNode, name string) string {
	t.Helper()
	node.vault = &listsVaults{name: name, path: t.TempDir()}
	return node.vault.path
}

// 「[Opus 5.6] Who asks about memory names no node: it is said once that memory is kept in a」
// 「[Opus 5.6] vault, the node that keeps the vault is found by it, and each memory is」
// 「[Opus 5.6] listed, read, written and forgotten there.」
func TestMemoryIsAnsweredByTheNodeThatKeepsIt(t *testing.T) {
	primary, peers := clusterOf(t, "Barn", "Harbour")
	vault := keepingVault(t, peers["Harbour"], "abcd")

	got, refused := askMemory(t, primary.QNTXServer, asRoot(), "keep", sigil.Sent{"name": "abcd", "place": "Minds"})
	require.Nil(t, refused, refused.GetSays())
	assert.Equal(t, "Minds", got.(*protocol.MemoryStores).GetPlace())

	_, refused = askMemory(t, primary.QNTXServer, asRoot(), "write", sigil.Sent{"store": "Birch", "memory": "the pond", "text": "The pond is drained in March."})
	require.Nil(t, refused, refused.GetSays())
	onDisk, err := os.ReadFile(filepath.Join(vault, "Minds", "Birch", "the pond.md"))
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

	assert.Equal(t, []string{"POST /api/memory/keep"}, peers["Barn"].asked, "a node that keeps no memory was asked for one")
}

// 「[Opus 5.6] What an agent writes stands in its own quotation where memory is kept too,」
// 「[Opus 5.6] where the request is the person's and nothing says an agent wrote it.」
func TestAnAgentsMemoryStandsInItsOwnQuotationAtAnotherNode(t *testing.T) {
	primary, peers := clusterOf(t, "Harbour")
	vault := keepingVault(t, peers["Harbour"], "abcd")
	_, refused := askMemory(t, primary.QNTXServer, asRoot(), "keep", sigil.Sent{"name": "abcd", "place": "Minds"})
	require.Nil(t, refused, refused.GetSays())

	_, refused = askMemory(t, primary.QNTXServer, asBirch(t, primary.QNTXServer), "write", sigil.Sent{"store": "Birch", "memory": "frost", "text": "Beds are covered."})
	require.Nil(t, refused, refused.GetSays())
	onDisk, err := os.ReadFile(filepath.Join(vault, "Minds", "Birch", "frost.md"))
	require.NoError(t, err)
	assert.Equal(t, "「[Birch] Beds are covered.」\n", string(onDisk))
}

// 「[Opus 5.6] The gate of the node that keeps memory is asked: whoever is not carried by」
// 「[Opus 5.6] its primary is refused there.」
func TestTheNodeThatKeepsMemoryAdmitsOnlyWhomItsPrimaryCarries(t *testing.T) {
	primary, peers := clusterOf(t, "Harbour")
	keepingVault(t, peers["Harbour"], "abcd")
	_, refused := askMemory(t, primary.QNTXServer, asRoot(), "keep", sigil.Sent{"name": "abcd", "place": "Minds"})
	require.Nil(t, refused, refused.GetSays())

	stranger := newClusterNode(t, 90)
	require.NoError(t, stranger.authHandler.DeclarePeer("Harbour", peers["Harbour"].did, []string{"garden"}, peers["Harbour"].url, peers["Harbour"].url))
	require.NoError(t, stranger.memoryIsKeptBy(peers["Harbour"].did))
	_, refused = askMemory(t, stranger.QNTXServer, asRoot(), "stores", sigil.Sent{})
	require.NotNil(t, refused, "a node that is not the primary was let in")
}

// 「[Opus 5.6] Memory said to be kept in another node's vault moves there, and one node」
// 「[Opus 5.6] keeps it: said of a vault here, no other does.」
func TestMemoryMovesToTheNodeThatIsSaidToKeepIt(t *testing.T) {
	primary, peers := clusterOf(t, "Barn", "Harbour")
	keepingVault(t, peers["Barn"], "abcd")
	keepingVault(t, peers["Harbour"], "efgh")
	keeper := func() string {
		peer, elsewhere, refused := primary.memoryKeeper(asRoot())
		require.Nil(t, refused, refused.GetSays())
		if !elsewhere {
			return "here"
		}
		return peer.Label
	}
	for _, said := range []struct{ vault, node string }{{"abcd", "Barn"}, {"efgh", "Harbour"}, {"efgh", "Harbour"}, {"abcd", "Barn"}} {
		_, refused := askMemory(t, primary.QNTXServer, asRoot(), "keep", sigil.Sent{"name": said.vault, "place": "Minds"})
		require.Nil(t, refused, refused.GetSays())
		assert.Equal(t, said.node, keeper())
	}

	here := &listsVaults{name: "ijkl", path: t.TempDir()}
	require.NoError(t, subsystem.Register(here))
	_, refused := askMemory(t, primary.QNTXServer, asRoot(), "keep", sigil.Sent{"name": "ijkl", "place": "Minds"})
	subsystem.Withdraw(linkedName)
	require.Nil(t, refused, refused.GetSays())
	assert.Equal(t, "here", keeper())

	_, refused = askMemory(t, primary.QNTXServer, asRoot(), "keep", sigil.Sent{"name": "efgh", "place": "Minds"})
	require.Nil(t, refused, refused.GetSays())
	assert.Equal(t, "Harbour", keeper())
	vault, err := primary.nodeRecords().MemoryVault()
	require.NoError(t, err)
	assert.Empty(t, vault.Memory, "what is kept at another node is still kept here")
}

// 「[Opus 5.6] Two nodes said to keep memory are both named, and neither is picked.」
func TestMemoryKeptByTwoIsRefused(t *testing.T) {
	primary, peers := clusterOf(t, "Barn", "Harbour")
	for _, name := range []string{"Barn", "Harbour"} {
		line, err := ucan.Give(primary.nodeDID.PrivateKey, peers[name].did, memoryKeeping)
		require.NoError(t, err)
		require.NoError(t, primary.held.TheNodesOwnRecords().CreateAttestation(line.As(primary.did, time.Now())))
	}

	_, refused := askMemory(t, primary.QNTXServer, asRoot(), "stores", sigil.Sent{})
	require.NotNil(t, refused)
	assert.Contains(t, refused.GetSays(), "Barn")
	assert.Contains(t, refused.GetSays(), "Harbour")
	assert.Empty(t, peers["Barn"].asked)
	assert.Empty(t, peers["Harbour"].asked)
}

// 「[Opus 5.6] No node said to keep memory is said as that, with what to do about it.」
func TestMemoryKeptNowhereInTheClusterIsSaid(t *testing.T) {
	primary, _ := clusterOf(t, "Harbour")
	_, refused := askMemory(t, primary.QNTXServer, asRoot(), "list", sigil.Sent{"store": "Birch"})
	require.NotNil(t, refused)
	assert.Equal(t, sigil.NotFound, refused.GetWhy())
	assert.Contains(t, refused.GetSays(), "no node is said to keep memory")

	_, refused = askMemory(t, primary.QNTXServer, asRoot(), "keep", sigil.Sent{"name": "abcd", "place": "Minds"})
	require.NotNil(t, refused)
	assert.Equal(t, sigil.NotFound, refused.GetWhy())
	assert.Contains(t, refused.GetSays(), "Harbour: ", "which node was asked is not said")
}

// 「[Opus 5.6] What was carried to a node is answered there. Two nodes that each say the」
// 「[Opus 5.6] other keeps memory do not send one question back and forth.」
func TestAMemoryAskedOfTheNodeThatKeepsItIsNotSentOn(t *testing.T) {
	primary, peers := clusterOf(t, "Harbour")
	harbour := peers["Harbour"]
	require.NoError(t, primary.memoryIsKeptBy(harbour.did))
	require.NoError(t, harbour.authHandler.DeclarePeer("Garden", primary.did, []string{"garden"}, primary.url, primary.url))
	require.NoError(t, harbour.memoryIsKeptBy(primary.did))

	_, refused := askMemory(t, primary.QNTXServer, asRoot(), "stores", sigil.Sent{})
	require.NotNil(t, refused)
	assert.Contains(t, refused.GetSays(), "Harbour is said to keep memory, and says: ")
	assert.NotContains(t, primary.asked, "GET /api/memory", "the question came back")
}

// 「[Opus 5.6] A name that leaves the store is refused before any node is asked.」
func TestAMemoryOutsideItsStoreIsSentNowhere(t *testing.T) {
	primary, peers := clusterOf(t, "Harbour")
	require.NoError(t, primary.memoryIsKeptBy(peers["Harbour"].did))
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
	_, refused := askMemory(t, primary.QNTXServer, asRoot(), "keep", sigil.Sent{"name": "abcd", "place": "Minds"})
	require.Nil(t, refused, refused.GetSays())
	require.NoError(t, os.MkdirAll(filepath.Join(vault, "Minds", "Birch"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(vault, "Minds", "Birch", "frost.md"), []byte("Cover the beds."), 0o644))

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
