package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	connect "connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectproto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/internal/access"
	appcfg "github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/internal/nodedid"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
	rnsv1 "github.com/teranos/ios-common/rns/v1"
	"github.com/teranos/ios-common/rns/v1/rnsv1connect"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/types/known/structpb"
)

// 「[Opus 5.5] theService is the contract served as the remote-notification-service serves」
// 「[Opus 5.5] it, keeping who signed each call and what it was asked.」
type theService struct {
	rnsv1connect.UnimplementedActivityServiceHandler
	mu      sync.Mutex
	signers []string
	started []*rnsv1.StartRequest
}

func (f *theService) Start(_ context.Context, asked *rnsv1.StartRequest) (*rnsv1.StartResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started = append(f.started, asked)
	return &rnsv1.StartResponse{Start: "the-start"}, nil
}

// 「[Opus 5.5] Ask refuses as the service refuses: the Connect code, the Reason as an」
// 「[Opus 5.5] ErrorInfo and the Error whole as a Struct.」
func (f *theService) Ask(context.Context, *rnsv1.AskRequest) (*rnsv1.AskResponse, error) {
	refused := connect.NewError(connect.CodeFailedPrecondition, "no feed was displayed since the last proposal")
	info, err := connectproto.NewErrorDetail(&errdetails.ErrorInfo{Reason: rnsv1.Reason_REASON_NO_FEED.String(), Domain: "rns"})
	if err != nil {
		return nil, err
	}
	whole, err := structpb.NewStruct(map[string]any{"sacred_error": map[string]any{"title": "the proposal was not asked"}})
	if err != nil {
		return nil, err
	}
	error, err := connectproto.NewErrorDetail(whole)
	if err != nil {
		return nil, err
	}
	return nil, refused.WithDetail(info).WithDetail(error)
}

// 「[Opus 5.5] serve is the service at an origin, keeping the issuer of each call's」
// 「[Opus 5.5] signature once it verifies for that origin.」
func (f *theService) serve(t *testing.T) string {
	server := connect.NewServer()
	rnsv1connect.RegisterActivityServiceHandler(server, f)
	contract := http.NewServeMux()
	connecthttp.Mount(contract, server)
	listening := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.signers = append(f.signers, signerOf(t, r.Header.Get("Authorization"), "http://"+r.Host))
		f.mu.Unlock()
		contract.ServeHTTP(w, r)
	}))
	t.Cleanup(listening.Close)
	return listening.URL
}

// 「[Opus 5.5] signerOf is the did:key that signed authorization for origin.」
func signerOf(t *testing.T, authorization, origin string) string {
	signed, ok := strings.CutPrefix(authorization, "Signed ")
	require.True(t, ok, "the call carries no signature: %q", authorization)
	parts := strings.Split(signed, ".")
	require.Len(t, parts, 3)
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	require.NoError(t, err)
	var claims struct {
		Issuer   string   `json:"iss"`
		Subject  string   `json:"sub"`
		Audience []string `json:"aud"`
	}
	require.NoError(t, json.Unmarshal(payload, &claims))
	assert.Equal(t, claims.Issuer, claims.Subject, "a caller signs for itself")
	assert.Contains(t, claims.Audience, origin)
	key, err := access.DecodeUserDID(claims.Issuer)
	require.NoError(t, err)
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	require.NoError(t, err)
	require.True(t, ed25519.Verify(key, []byte(parts[0]+"."+parts[1]), sig), "the signature does not verify as %s's", claims.Issuer)
	return claims.Issuer
}

func rnsNode(t *testing.T, origin string) *QNTXServer {
	node := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, ed25519.SeedSize))
	return &QNTXServer{
		deps:    &serverDependencies{cfg: &appcfg.Config{RNS: appcfg.RNSConfig{Origin: origin}}},
		nodeDID: &nodedid.Handler{PrivateKey: node},
	}
}

func asTheAgent(did string) context.Context {
	r := httptest.NewRequest(http.MethodPost, "/api/rns/Start", nil)
	r = r.WithContext(auth.WithAdmission(r.Context(), auth.Admission{Grant: &auth.Grant{DID: did}}))
	return sigil.WithCaller(r.Context(), r)
}

func rnsAnswer(t *testing.T, s *QNTXServer, name string) sigil.Answer {
	signum, err := s.rnsSignum()
	require.NoError(t, err)
	// 「[Opus 5.5] Served as the node serves its signa: what each sigil gives read from its answer, and checked.」
	signum, err = answeredOf(signum)
	require.NoError(t, err)
	require.NoError(t, signum.Check())
	return signum.Answers[name]
}

// "1. agents"
//
// 「[Opus 5.5] Each agent is its own caller: the node signs each agent's call with a key」
// 「[Opus 5.5] it derives for that agent, so two agents are two callers, and never meet.」
func TestEachAgentStartsAsItsOwnCaller(t *testing.T) {
	service := &theService{}
	s := rnsNode(t, service.serve(t))
	start := rnsAnswer(t, s, "Start")

	sent := sigil.Sent{
		"activity": "Perf", "phone": "the-phone", "word": "Cumulus", "title": "Merge #33 into main?",
		"a2ui": `[{"surfaceUpdate":{"components":[{"id":"root"}]}}]`,
		"ends": "2026-12-22T18:00:00Z",
	}
	answered, refused := start(asTheAgent("did:key:a"), sent)
	require.Nil(t, refused, "%v", refused)
	assert.Equal(t, "the-start", answered.(*rnsv1.StartResponse).GetStart())
	_, refused = start(asTheAgent("did:key:b"), sent)
	require.Nil(t, refused, "%v", refused)

	keyOf := func(agent string) string {
		key, err := access.DeriveKey(s.nodeDID.PrivateKey, rnsPurpose+agent)
		require.NoError(t, err)
		return access.EncodeDIDKey(key.Public().(ed25519.PublicKey))
	}
	assert.Equal(t, []string{keyOf("did:key:a"), keyOf("did:key:b")}, service.signers)
	assert.NotEqual(t, service.signers[0], service.signers[1], "two agents are two callers")

	// 「[Opus 5.5] What the agent set is what the service is told: its A2UI as it wrote it, its end as it wrote it.」
	asked := service.started[0]
	assert.Equal(t, "Cumulus", asked.GetWord())
	require.Len(t, asked.GetA2Ui(), 1)
	assert.Contains(t, asked.GetA2Ui()[0].AsMap(), "surfaceUpdate")
	assert.Equal(t, "2026-12-22T18:00:00Z", asked.GetEnds().AsTime().UTC().Format("2006-01-02T15:04:05Z"))
}

// 「[Opus 5.5] What the service refuses reaches the agent whole: its Reason, and its Error as the service wrote it.」
func TestTheServicesRefusalReachesTheAgentWhole(t *testing.T) {
	s := rnsNode(t, (&theService{}).serve(t))
	_, refused := rnsAnswer(t, s, "Ask")(asTheAgent("did:key:a"), sigil.Sent{"activity": "Perf", "proposal": "merge", "of": "f1"})
	require.NotNil(t, refused)
	assert.Equal(t, sigil.Failed, refused.GetWhy())
	assert.Contains(t, refused.GetSays(), "no feed was displayed since the last proposal")
	assert.Contains(t, refused.GetSays(), "reason REASON_NO_FEED")
	assert.Contains(t, refused.GetSays(), `"title":"the proposal was not asked"`)
}

// "it’s ridiculous, it should just be the user of connector"
//
// 「[Fable 5.2] A person starts an activity as themselves: through their connector and in」
// 「[Fable 5.2] their own session they are one caller, and another person is another.」
func TestAPersonAsksAsThemselvesThroughTheirConnector(t *testing.T) {
	service := &theService{}
	s := rnsNode(t, service.serve(t))
	as := func(admitted auth.Admission) context.Context {
		r := httptest.NewRequest(http.MethodPost, "/api/rns/Start", nil)
		r = r.WithContext(auth.WithAdmission(r.Context(), admitted))
		return sigil.WithCaller(r.Context(), r)
	}
	for _, admitted := range []auth.Admission{
		{Identity: "apple:x", ClientDID: "did:key:client", TokenDID: "did:key:token"},
		{Identity: "apple:x"},
		{Identity: "apple:y", ClientDID: "did:key:client", TokenDID: "did:key:token"},
	} {
		_, refused := rnsAnswer(t, s, "Start")(as(admitted), sigil.Sent{"activity": "Uncle"})
		require.Nil(t, refused, refused.GetSays())
	}
	require.Len(t, service.signers, 3)
	assert.Equal(t, service.signers[0], service.signers[1], "a person's connector and their own session are one caller")
	assert.NotEqual(t, service.signers[0], service.signers[2], "two persons are two callers")
}

// 「[Fable 5.2] Nobody the node admitted, and a token issued through another client than」
// 「[Fable 5.2] its grant's, ask no activity.」
func TestNobodyAsksNoActivity(t *testing.T) {
	service := &theService{}
	s := rnsNode(t, service.serve(t))
	for _, admitted := range []auth.Admission{
		{},
		{Identity: "apple:x", ClientDID: "did:key:other", Grant: &auth.Grant{DID: "did:key:a"}},
	} {
		r := httptest.NewRequest(http.MethodPost, "/api/rns/Start", nil)
		r = r.WithContext(auth.WithAdmission(r.Context(), admitted))
		_, refused := rnsAnswer(t, s, "Start")(sigil.WithCaller(r.Context(), r), sigil.Sent{"activity": "Uncle"})
		require.NotNil(t, refused)
		assert.Equal(t, sigil.NotAllowed, refused.GetWhy())
	}
	assert.Empty(t, service.signers, "the service was asked")
}

// 「[Opus 5.5] A node that names no service says so.」
func TestANodeThatNamesNoServiceSaysSo(t *testing.T) {
	_, refused := rnsAnswer(t, rnsNode(t, ""), "End")(asTheAgent("did:key:a"), sigil.Sent{"activity": "Perf"})
	require.NotNil(t, refused)
	assert.Contains(t, refused.GetSays(), "[rns] origin")
}
