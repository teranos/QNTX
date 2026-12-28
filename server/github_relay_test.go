package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/teranos/QNTX/internal/access"
	"github.com/teranos/QNTX/internal/nodedid"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/plugin/grpc/services"
	"github.com/teranos/QNTX/pulse/async"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// "why cant we make q relay it"
// "I WANT TO KILL THIS IDEA, I DONT WANT TO MAINTAIN TOKENS, AGENNTS KEEP REACHING FOR IT AND CREATING MORE TOKENS, THIS ISNT SECURE"
// 「[Opus 5.5] A relay asks the node that holds the App as this node, signed by its own key」
// 「[Opus 5.5] for that node's origin, once: nothing reusable leaves either node.」
func TestARelayAsksTheNodeThatHoldsTheAppAsItself(t *testing.T) {
	var asked map[string]any
	var authorization string
	q := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, githubPath+"/ask", r.URL.Path)
		authorization = r.Header.Get("Authorization")
		require.NoError(t, json.NewDecoder(r.Body).Decode(&asked))
		_ = json.NewEncoder(w).Encode(map[string]any{"answer": map[string]any{"html_url": "https://github.com/o/r/pull/9"}})
	}))
	defer q.Close()
	s := githubKnowingServer(t)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	s.nodeDID = &nodedid.Handler{PrivateKey: key}
	require.NoError(t, s.nodeRecords().SetRelay(rootAccount, GitHubRelay{URL: q.URL}))

	answered, err := linkedHost{s}.AskGitHub(context.Background(), "CreateAPullRequest", map[string]any{"owner": "o", "repo": "r"})
	require.NoError(t, err)

	// 「[Opus 5.5] What came back through the relay reads as what this node's own GitHubService」
	// 「[Opus 5.5] answers: devkq's org binding, on 2026-11-27, read q's answer as a failure saying nothing.」
	assert.JSONEq(t, `{"success":true,"html_url":"https://github.com/o/r/pull/9"}`, string(answered))
	assert.Equal(t, "CreateAPullRequest", asked["operation"])
	assert.JSONEq(t, `{"owner":"o","repo":"r"}`, asked["request"].(string))

	signed, isSigned := strings.CutPrefix(authorization, "Signed ")
	require.True(t, isSigned, "the relay presented %q, not the node's signature", authorization)
	var claims jwt.RegisteredClaims
	_, err = jwt.ParseWithClaims(signed, &claims, func(*jwt.Token) (any, error) { return key.Public(), nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodEdDSA.Alg()}))
	require.NoError(t, err, "the relay's signature is not the node's own key's")
	assert.Equal(t, access.EncodeDIDKey(key.Public().(ed25519.PublicKey)), claims.Issuer)
	assert.Equal(t, jwt.ClaimStrings{q.URL}, claims.Audience)
}

// 「[Opus 5.5] GitHub's refusal, relayed, is said as this node's own GitHubService says it,」
// 「[Opus 5.5] "operation: what GitHub said": k's vault, on 2026-11-28, read q's relayed 404 for」
// 「[Opus 5.5] obsidian-syncbvh as q failing, and so never made the branch it sends to.」
func TestGitHubsRefusalThroughARelayIsSaidAsTheNodesOwn(t *testing.T) {
	said := "GetABranch: GitHub GET /repos/o/r/branches/obsidian-syncbvh answered 404: Branch not found"
	q := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "ERR-1", "error": said, "timestamp": 1})
	}))
	defer q.Close()
	s := githubKnowingServer(t)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	s.nodeDID = &nodedid.Handler{PrivateKey: key}
	require.NoError(t, s.nodeRecords().SetRelay(rootAccount, GitHubRelay{URL: q.URL}))

	_, err = linkedHost{s}.AskGitHub(context.Background(), "GetABranch", map[string]any{})
	require.Error(t, err)
	assert.Equal(t, said, err.Error())
}

func TestARelaysRefusalIsTheAskersError(t *testing.T) {
	q := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"not ROOT"}`))
	}))
	defer q.Close()
	s := githubKnowingServer(t)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	s.nodeDID = &nodedid.Handler{PrivateKey: key}
	require.NoError(t, s.nodeRecords().SetRelay(rootAccount, GitHubRelay{URL: q.URL}))

	_, err = linkedHost{s}.AskGitHub(context.Background(), "GetAPullRequest", map[string]any{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "403")
	assert.Contains(t, err.Error(), "not ROOT")
}

// 「[Opus 5.5] A node that runs without login holds its own key all the same, and asks」
// 「[Opus 5.5] as itself with it: devkq, on 2026-11-27, ran with auth off and the relay」
// 「[Opus 5.5] reached for the auth handler it did not have.」
func TestANodeWithoutLoginAsksAsItself(t *testing.T) {
	var authorization string
	q := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(map[string]any{"answer": map[string]any{}})
	}))
	defer q.Close()
	s := githubKnowingServer(t)
	require.NoError(t, s.nodeRecords().SetRelay(rootAccount, GitHubRelay{URL: q.URL}))
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	s.nodeDID = &nodedid.Handler{PrivateKey: key}
	s.authHandler = nil

	_, err = linkedHost{s}.AskGitHub(context.Background(), "GetAPullRequest", map[string]any{})
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(authorization, "Signed "), "a node without login asked with %q", authorization)
}

// 「[Opus 5.5] A node with no key of its own asks through no relay: it has nothing to ask as.」
func TestANodeWithNoKeyAsksThroughNoRelay(t *testing.T) {
	q := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the relay was asked by a node with no key: %s", r.Header.Get("Authorization"))
	}))
	defer q.Close()
	s := githubKnowingServer(t)
	require.NoError(t, s.nodeRecords().SetRelay(rootAccount, GitHubRelay{URL: q.URL}))

	_, err := linkedHost{s}.AskGitHub(context.Background(), "GetAPullRequest", map[string]any{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no key of its own")
}

// 「[Opus 5.5] The relay sigil takes where the App is, and nothing to ask it with.」
func TestARelayTakesNoToken(t *testing.T) {
	for _, held := range githubRelaySigil().GetTakes() {
		assert.NotEqual(t, "token_ref", held.GetName())
	}
}

func TestANodeWithNoRelayHasNone(t *testing.T) {
	s := githubKnowingServer(t)
	_, found, err := s.nodeRecords().Relay()
	require.NoError(t, err)
	assert.False(t, found)
}

// 「[Opus 5.5] A relay is an origin, over HTTPS or on this machine: the node signs what it」
// 「[Opus 5.5] hands over and sends it nowhere a path or plain HTTP across a network takes it.」
func TestARelayIsAnOriginOverHTTPSOrThisMachine(t *testing.T) {
	g := &gitHub{host: githubKnowingServer(t)}
	for _, refused := range []string{"http://q.example.com", "https://q.example.com/api", "https://q.example.com/?x=1"} {
		_, refusal := g.githubRelay(context.Background(), map[string]string{"url": refused})
		assert.NotNil(t, refusal, "the relay %s was taken", refused)
	}
	for _, taken := range []string{"https://api.q.sbvh.nl", "https://api.q.sbvh.nl/", "http://127.0.0.1:8791", "http://localhost:8791"} {
		_, refusal := g.githubRelay(context.Background(), map[string]string{"url": taken})
		assert.Nil(t, refusal, "the relay %s was refused", taken)
	}
}

// 「[Opus 5.5] A relay written before the rule is held to it when asked, before anything is signed.」
func TestARelayOverPlainHTTPElsewhereIsNotAsked(t *testing.T) {
	s := githubKnowingServer(t)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	s.nodeDID = &nodedid.Handler{PrivateKey: key}
	require.NoError(t, s.nodeRecords().SetRelay(rootAccount, GitHubRelay{URL: "http://q.example.com"}))

	_, err = linkedHost{s}.AskGitHub(context.Background(), "GetAPullRequest", map[string]any{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not HTTPS")
}

// 「[Opus 5.5] The signature goes to the relay and nowhere it is sent on to.」
func TestARelayFollowsNoRedirect(t *testing.T) {
	elsewhere := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("the relay's signature followed a redirect: %s", r.Header.Get("Authorization"))
	}))
	defer elsewhere.Close()
	q := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer q.Close()
	s := githubKnowingServer(t)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	s.nodeDID = &nodedid.Handler{PrivateKey: key}
	require.NoError(t, s.nodeRecords().SetRelay(rootAccount, GitHubRelay{URL: q.URL}))

	_, err = linkedHost{s}.AskGitHub(context.Background(), "GetAPullRequest", map[string]any{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "307")
}

// 「[Opus 5.5] A relay written with a trailing slash signs for the origin all the same.」
func TestARelaySignsForItsOrigin(t *testing.T) {
	var authorization string
	q := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(map[string]any{"answer": map[string]any{}})
	}))
	defer q.Close()
	s := githubKnowingServer(t)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	s.nodeDID = &nodedid.Handler{PrivateKey: key}
	require.NoError(t, s.nodeRecords().SetRelay(rootAccount, GitHubRelay{URL: q.URL + "/"}))

	_, err = linkedHost{s}.AskGitHub(context.Background(), "GetAPullRequest", map[string]any{})
	require.NoError(t, err)
	var claims jwt.RegisteredClaims
	_, err = jwt.ParseWithClaims(strings.TrimPrefix(authorization, "Signed "), &claims,
		func(*jwt.Token) (any, error) { return key.Public(), nil }, jwt.WithValidMethods([]string{jwt.SigningMethodEdDSA.Alg()}))
	require.NoError(t, err)
	assert.Equal(t, jwt.ClaimStrings{q.URL}, claims.Audience)
}

// 「[Opus 5.5] An ask made as one installation is relayed as that installation: the far node」
// 「[Opus 5.5] otherwise finds it by a repository the request does not name.」
func TestARelayCarriesTheInstallationItIsAskedAs(t *testing.T) {
	var asked map[string]any
	q := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Each request read on its own: decoding into a map keeps what the one before left.
		this := map[string]any{}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&this))
		asked = this
		_ = json.NewEncoder(w).Encode(map[string]any{"answer": map[string]any{}})
	}))
	defer q.Close()
	s := githubKnowingServer(t)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	s.nodeDID = &nodedid.Handler{PrivateKey: key}
	require.NoError(t, s.nodeRecords().SetRelay(rootAccount, GitHubRelay{URL: q.URL}))

	_, err = linkedHost{s}.AskGitHub(services.AsInstallationOf(context.Background(), 42),
		"ListRepositoriesAccessibleToTheAppInstallation", map[string]any{})
	require.NoError(t, err)
	assert.Equal(t, "42", asked["installation"])

	_, err = linkedHost{s}.AskGitHub(context.Background(), "GetAPullRequest", map[string]any{})
	require.NoError(t, err)
	_, named := asked["installation"]
	assert.False(t, named, "an ask made as no installation named one")
}

// "why cant we make q relay it"
// "QNTX is supposed to direct the runner"
// 「[Opus 5.5] k's node holds no App: the runner it starts for a job is asked of the node that does.」
func TestANodeWithoutTheAppAsksForItsRunnerThroughTheRelay(t *testing.T) {
	var asked map[string]any
	q := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, json.NewDecoder(r.Body).Decode(&asked))
		_ = json.NewEncoder(w).Encode(map[string]any{"answer": map[string]any{"encoded_jit_config": "config-of-k-7001"}})
	}))
	defer q.Close()
	s := githubKnowingServer(t)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	s.nodeDID = &nodedid.Handler{PrivateKey: key}
	require.NoError(t, s.nodeRecords().SetRelay(rootAccount, GitHubRelay{URL: q.URL}))

	config, err := newOneJobRuns(s).ask(context.Background(), "teranos", "pyre", "k-7001", []string{"self-hosted", "imac"})
	require.NoError(t, err)

	assert.Equal(t, "config-of-k-7001", config)
	assert.Equal(t, "CreateConfigurationForAJustInTimeRunnerForARepository", asked["operation"])
	assert.JSONEq(t, `{"owner":"teranos","repo":"pyre","name":"k-7001","runner_group_id":1,"labels":["self-hosted","imac"]}`, asked["request"].(string))

	// 「[Opus 5.5] What the relay is sent is what GitHubService takes.」
	takes := &protocol.GitHubCreateConfigurationForAJustInTimeRunnerForARepositoryRequest{}
	require.NoError(t, protojson.Unmarshal([]byte(asked["request"].(string)), takes))
}

// "i am disconnected"
//
// 「[Opus 5.5] A far node that is not there is told from one that answered no: what asked it waits for the」
// 「[Opus 5.5] first, and fails on the second.」
func TestAFarNodeThatIsNotThereIsAway(t *testing.T) {
	status, says := http.StatusServiceUnavailable, "QNTX did not answer, and laye is still here"
	q := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(says))
	}))
	s := githubKnowingServer(t)
	require.NoError(t, s.nodeRecords().SetRelay(rootAccount, GitHubRelay{URL: q.URL}))
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	s.nodeDID = &nodedid.Handler{PrivateKey: key}
	s.authHandler = nil
	asks := func() []error {
		_, asked := linkedHost{s}.AskGitHub(context.Background(), "GetAPullRequest", map[string]any{})
		_, credential := linkedHost{s}.GitCredential(context.Background(), "o", "r")
		return []error{asked, credential}
	}

	for _, err := range asks() {
		require.ErrorIs(t, err, async.ErrAway)
		assert.Contains(t, err.Error(), "QNTX did not answer", "what was said is still said")
	}
	status, says = http.StatusBadGateway, ""
	for _, err := range asks() {
		require.ErrorIs(t, err, async.ErrAway, "the proxy reached nobody")
	}
	says = `{"error":"GitHub did not answer"}`
	for _, err := range asks() {
		require.Error(t, err)
		assert.NotErrorIs(t, err, async.ErrAway, "the far node was there, and said why")
	}
	status = http.StatusForbidden
	for _, err := range asks() {
		require.Error(t, err)
		assert.NotErrorIs(t, err, async.ErrAway)
	}
	q.Close()
	for _, err := range asks() {
		require.ErrorIs(t, err, async.ErrAway)
	}
}
