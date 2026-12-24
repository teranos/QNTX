package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/plugin/grpc"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/plugin/grpc/services"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// sigilPlugin is fakePlugin handing the node signa, answering what a sigil
// hands it with whatever the test set, and keeping what it was handed.
type sigilPlugin struct {
	fakePlugin
	from   protocol.SigilsFrom
	signa  []*protocol.Signum
	routes []*protocol.RouteInfo
	answer *protocol.HTTPResponse
	handed []*protocol.HTTPRequest
	// during is what the plugin does while the call is open, before answering.
	during func(*protocol.HTTPRequest)
	// unanswered is the call failing, as a plugin's connection does.
	unanswered error
}

func (p *sigilPlugin) GetSigilsFrom() protocol.SigilsFrom { return p.from }

func (p *sigilPlugin) GetSigna() []*protocol.Signum { return p.signa }

func (p *sigilPlugin) GetHTTPRoutes() []*protocol.RouteInfo { return p.routes }

func (p *sigilPlugin) AnswerHTTP(_ context.Context, req *protocol.HTTPRequest) (*protocol.HTTPResponse, error) {
	p.handed = append(p.handed, req)
	if p.during != nil {
		p.during(req)
	}
	if p.unanswered != nil {
		return nil, p.unanswered
	}
	return p.answer, nil
}

// headerOf is one header of a request a plugin was handed.
func headerOf(req *protocol.HTTPRequest, name string) []string {
	for _, h := range req.GetHeaders() {
		if h.GetName() == name {
			return h.GetValues()
		}
	}
	return nil
}

// stub's own shape: a read that takes a kind out of a few, and an observe
// that takes a body.
func stubSignum(name string) *protocol.Signum {
	return &protocol.Signum{
		Name: name,
		Sigils: []*protocol.Sigil{
			{
				Name: "read",
				Does: "What is observed of a kind.",
				Takes: []*protocol.Param{
					{Name: "kind", Says: "The kind.", Required: true, OneOf: []string{"competitor"}},
					{Name: "name", Says: "One subject."},
				},
				Gives: []*protocol.Field{{Name: "observed", Says: "Whether it is."}},
				Http:  &protocol.Endpoint{Method: http.MethodGet, Path: "/api/" + name + "/read"},
			},
			{
				Name: "observe",
				Does: "Write down what was seen.",
				Takes: []*protocol.Param{
					{Name: "kind", Says: "The kind.", Required: true},
					{Name: "value", Says: "What was seen.", Required: true},
				},
				Gives: []*protocol.Field{{Name: "observed", Says: "Whether it is."}},
				Http:  &protocol.Endpoint{Method: http.MethodPost, Path: "/api/" + name + "/observe"},
			},
		},
	}
}

// sigilServingServer is pluginServingServer with a plugin that hands the node
// signa, served the way cmd/qntx/qntx/main.go serves them once Initialize is done.
func sigilServingServer(t *testing.T, p *sigilPlugin) (*QNTXServer, map[auth.Level]string) {
	t.Helper()
	srv, tokens := pluginServingServer(t, "other")
	require.NoError(t, srv.pluginRegistry.Register(p))
	srv.pluginRegistry.MarkReady(p.name)
	srv.RegisterPluginMux(p.name)
	return srv, tokens
}

// "a plugin hands the node a Signum to say what it can do". Its sigils are
// served on their paths as the node's own are: what was sent is read against
// what the sigil takes before the plugin is asked, the plugin is handed the
// path below /api/{plugin}, and what it answers is held to what the sigil gives.
func TestAPluginsSigilIsServedOnItsPath(t *testing.T) {
	p := &sigilPlugin{
		fakePlugin: fakePlugin{name: "stub"},
		signa:      []*protocol.Signum{stubSignum("stub")},
		from:       protocol.SigilsFrom_SIGILS_FROM_SIGNA,
		answer:     &protocol.HTTPResponse{StatusCode: http.StatusOK, Body: []byte(`{"observed":true}`)},
	}
	srv, tokens := sigilServingServer(t, p)

	w := httptest.NewRecorder()
	srv.served.ServeHTTP(w, asBearer(http.MethodGet, "/api/stub/read?kind=competitor&name=acme", tokens[auth.LevelRoot]))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"observed":true}`, w.Body.String())
	require.Len(t, p.handed, 1)
	assert.Equal(t, http.MethodGet, p.handed[0].GetMethod())
	assert.Equal(t, "/read?kind=competitor&name=acme", p.handed[0].GetPath())

	// A body rides as a JSON object of what the sigil takes, and nothing else.
	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/stub/observe",
		strings.NewReader(`{"kind":"competitor","value":"true","extra":"dropped"}`))
	req.Header.Set("Authorization", authorizationFor(tokens[auth.LevelRoot]))
	srv.served.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Len(t, p.handed, 2)
	assert.Equal(t, "/observe", p.handed[1].GetPath())
	assert.JSONEq(t, `{"kind":"competitor","value":"true"}`, string(p.handed[1].GetBody()))

	// Refused by the sigil, the plugin is never asked.
	w = httptest.NewRecorder()
	srv.served.ServeHTTP(w, asBearer(http.MethodGet, "/api/stub/read?kind=supplier", tokens[auth.LevelRoot]))
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "read takes kind as one of competitor")
	assert.Len(t, p.handed, 2, "the plugin was asked something its sigil refuses")

	// An answer that carries what the sigil never said it gives is the plugin
	// failing, and the caller is told why, not what it carried.
	p.answer = &protocol.HTTPResponse{StatusCode: http.StatusOK, Body: []byte(`{"observed":true,"secret":"hush"}`)}
	w = httptest.NewRecorder()
	srv.served.ServeHTTP(w, asBearer(http.MethodGet, "/api/stub/read?kind=competitor", tokens[auth.LevelRoot]))
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Contains(t, w.Body.String(), "read of stub failed: the answer carries secret, which read never said it gives")
	assert.NotContains(t, w.Body.String(), "hush")

	// The plugin says no in the sigil's terms, and the caller gets it as the
	// node's own sigils give theirs.
	p.answer = &protocol.HTTPResponse{StatusCode: http.StatusBadRequest,
		Body: []byte(`{"why":"not one of","param":"name","says":"acme is not a subject of competitor"}`)}
	w = httptest.NewRecorder()
	srv.served.ServeHTTP(w, asBearer(http.MethodGet, "/api/stub/read?kind=competitor&name=acme", tokens[auth.LevelRoot]))
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "acme is not a subject of competitor")

	// A plugin sigil is ROOT's until a line opens it, as any plugin path is.
	w = httptest.NewRecorder()
	srv.served.ServeHTTP(w, asBearer(http.MethodGet, "/api/stub/read?kind=competitor", tokens[auth.LevelSuper]))
	assert.Equal(t, http.StatusForbidden, w.Code)
}

// datapunt's connection went down mid-call, and its caller read only that
// read of datapunt failed. A plugin's sigil that failed tells its caller why.
func TestAPluginsSigilThatFailedSaysWhy(t *testing.T) {
	p := &sigilPlugin{
		fakePlugin: fakePlugin{name: "stub"},
		signa:      []*protocol.Signum{stubSignum("stub")},
		from:       protocol.SigilsFrom_SIGILS_FROM_SIGNA,
		unanswered: status.Error(codes.Unavailable, "error reading from server: EOF"),
	}
	srv, tokens := sigilServingServer(t, p)

	w := httptest.NewRecorder()
	srv.served.ServeHTTP(w, asBearer(http.MethodGet, "/api/stub/read?kind=competitor", tokens[auth.LevelRoot]))
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Contains(t, w.Body.String(), "read of stub failed: ")
	assert.Contains(t, w.Body.String(), "rpc error: code = Unavailable desc = error reading from server: EOF")
}

// Who is asking reaches the plugin as the node admitted them, and a caller
// saying otherwise is not what arrives.
func TestAPluginIsToldWhoIsAsking(t *testing.T) {
	p := &sigilPlugin{
		fakePlugin: fakePlugin{name: "stub"},
		signa:      []*protocol.Signum{stubSignum("stub")},
		from:       protocol.SigilsFrom_SIGILS_FROM_SIGNA,
		answer:     &protocol.HTTPResponse{StatusCode: http.StatusOK, Body: []byte(`{"observed":true}`)},
	}
	srv, tokens := sigilServingServer(t, p)

	req := asBearer(http.MethodGet, "/api/stub/read?kind=competitor", tokens[auth.LevelRoot])
	req.Header.Set(HeaderAsker, "did:key:somebody-else")
	srv.served.ServeHTTP(httptest.NewRecorder(), req)

	require.Len(t, p.handed, 1)
	assert.Equal(t, []string{rootAccount}, headerOf(p.handed[0], HeaderAsker))
}

// "i know i minted the oauth specifically for Manus to use and the token even
// has a name". A connector's token acts as the person, and the plugin is told
// the person and also which token asked and through which client. A token with
// a grant is named the same way.
func TestAPluginIsToldWhichTokenAsked(t *testing.T) {
	held := stubSignum("stub").GetSigils()[0]
	headers := func(admitted auth.Admission) map[string][]string {
		ctx := auth.WithAdmission(context.Background(), admitted)
		req, err := forwarded("stub", held, map[string]any{"kind": "competitor"}, ctx)
		require.NoError(t, err)
		out := map[string][]string{}
		for _, h := range req.GetHeaders() {
			out[h.GetName()] = h.GetValues()
		}
		return out
	}

	connector := auth.Admitted(auth.LevelRoot, "Clean")
	connector.Identity = rootAccount
	connector.ClientDID = "did:key:zclient"
	connector.TokenDID = "did:key:ztoken"
	connector.TokenLabel = "ManusClean"
	got := headers(connector)
	assert.Equal(t, []string{rootAccount}, got[HeaderAsker])
	assert.Equal(t, []string{"did:key:ztoken"}, got[HeaderAskerDID])
	assert.Equal(t, []string{"ManusClean"}, got[HeaderAskerLabel])
	assert.Equal(t, []string{"did:key:zclient"}, got[HeaderAskerClient])

	token := auth.Admitted(auth.LevelToken, "Clean")
	token.Identity = rootAccount
	token.Grant = &auth.Grant{DID: "did:key:zgrant", Label: "a-script"}
	got = headers(token)
	assert.Equal(t, []string{"did:key:zgrant"}, got[HeaderAskerDID])
	assert.Equal(t, []string{"a-script"}, got[HeaderAskerLabel])
	assert.Equal(t, []string{""}, got[HeaderAskerClient], "a token no client issued was named a client")

	// A person with a passkey is the person, and nothing more.
	person := auth.Admitted(auth.LevelRoot)
	person.Identity = rootAccount
	person.UserID = "US-ROOT-1"
	got = headers(person)
	assert.Equal(t, []string{rootAccount}, got[HeaderAsker])
	assert.Equal(t, []string{"US-ROOT-1"}, got[HeaderAskerUser])
	assert.Equal(t, []string{string(auth.LevelRoot)}, got[HeaderAskerLevel])
	assert.Equal(t, []string{""}, got[HeaderAskerDID])
	assert.Equal(t, []string{""}, got[HeaderAskerLabel])
	assert.Equal(t, []string{""}, got[HeaderAskerClient])
}

// A plugin answering a sigil reads and writes where its caller acts, through
// the token the node hands it for that call, and the token ends with the call.
func TestAPluginIsHandedTheStoreOfItsCallersNamespace(t *testing.T) {
	p := &sigilPlugin{
		fakePlugin: fakePlugin{name: "stub"},
		signa:      []*protocol.Signum{stubSignum("stub")},
		from:       protocol.SigilsFrom_SIGILS_FROM_SIGNA,
		answer:     &protocol.HTTPResponse{StatusCode: http.StatusOK, Body: []byte(`{"observed":true}`)},
	}
	srv, tokens := sigilServingServer(t, p)
	var reached ats.AttestationStore
	var open bool
	p.during = func(req *protocol.HTTPRequest) {
		token := headerOf(req, HeaderStoreToken)
		require.Len(t, token, 1)
		reached, open = srv.storeOfCall(token[0])
	}

	w := httptest.NewRecorder()
	srv.served.ServeHTTP(w, asBearer(http.MethodGet, "/api/stub/read?kind=competitor", tokens[auth.LevelRoot]))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	require.Len(t, p.handed, 1)
	assert.True(t, open, "the token handed for the call reached no store while the call was open")
	assert.Same(t, srv.held.Served(), reached, "the call reached another store than the one its caller acts in")
	_, still := srv.storeOfCall(headerOf(p.handed[0], HeaderStoreToken)[0])
	assert.False(t, still, "the call's token outlived the call")
}

// "it will also be namespace specific, and cant be system of default"
func TestAPluginIsToldTheNamespaceOfItsCall(t *testing.T) {
	p := &sigilPlugin{
		fakePlugin: fakePlugin{name: "stub"},
		signa:      []*protocol.Signum{stubSignum("stub")},
		from:       protocol.SigilsFrom_SIGILS_FROM_SIGNA,
		answer:     &protocol.HTTPResponse{StatusCode: http.StatusOK, Body: []byte(`{"observed":true}`)},
	}
	srv, tokens := sigilServingServer(t, p)

	req := asBearer(http.MethodGet, "/api/stub/read?kind=competitor", tokens[auth.LevelRoot])
	req.Header.Set(HeaderNamespace, "somewhere-else")
	w := httptest.NewRecorder()
	srv.served.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	require.Len(t, p.handed, 1)
	assert.Equal(t, []string{srv.held.ServedUniverse().Name()}, headerOf(p.handed[0], HeaderNamespace))
}

// A plugin's sigil is one tool, as the node's are, and asked over MCP it is
// the plugin that answers.
func TestAPluginsSigilIsATool(t *testing.T) {
	p := &sigilPlugin{
		fakePlugin: fakePlugin{name: "stub"},
		signa:      []*protocol.Signum{stubSignum("stub")},
		from:       protocol.SigilsFrom_SIGILS_FROM_SIGNA,
		answer:     &protocol.HTTPResponse{StatusCode: http.StatusOK, Body: []byte(`{"observed":false}`)},
	}
	srv, _ := sigilServingServer(t, p)

	named := map[string]*mcp.Tool{}
	for _, tool := range toolsOffered(t, srv) {
		named[tool.Name] = tool
	}
	require.Contains(t, named, "stub_read")
	require.Contains(t, named, "stub_observe")
	assert.Equal(t, "What is observed of a kind.", named["stub_read"].Description)

	raw, err := json.Marshal(named["stub_read"].InputSchema)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"enum":["competitor"]`)

	var read heldBy
	for _, signum := range srv.checkedSigna() {
		for _, held := range signum.GetSigils() {
			if signum.GetName() == "stub" && held.GetName() == "read" {
				read = heldBy{signum: "stub", sigil: held, answer: signum.Answers["read"]}
			}
		}
	}
	require.NotNil(t, read.sigil)
	admits := func(_ string, _ auth.Reach, next http.HandlerFunc) http.HandlerFunc { return next }
	everyone := func(string, heldBy) (auth.Reach, bool) { return auth.Reach{}, true }
	answered := overMCP(context.Background(), admits, everyone, httptest.NewRequest(http.MethodPost, "/mcp", nil), read,
		map[string]any{"kind": "competitor"}, promisedBy(t, read.sigil))
	require.False(t, answered.IsError, textOf(t, answered))
	assert.JSONEq(t, `{"observed":false}`, textOf(t, answered))
}

// "any plugin to be its own signum without the plugin having to define it"
//
// "the plugin should just be able to declare routes"
//
// Each declared route is a tool. What arrives is handed to the plugin whole,
// what the plugin says comes back in its words, and over HTTP the routes stay
// the plugin's own.
func TestAPluginsDeclaredRoutesAreItsSigils(t *testing.T) {
	p := &sigilPlugin{
		fakePlugin: fakePlugin{name: "stub"},
		from:       protocol.SigilsFrom_SIGILS_FROM_HTTP_ROUTES,
		routes: []*protocol.RouteInfo{
			{Method: http.MethodPost, Path: "/book/new", Description: "Start a booking."},
			{Method: http.MethodPost, Path: "/kvk/zoek/naam", Description: "Find companies by trade name."},
		},
		answer: &protocol.HTTPResponse{StatusCode: http.StatusOK, Body: []byte(`{"resultaten":[]}`)},
	}
	srv, _ := sigilServingServer(t, p)

	named := map[string]*mcp.Tool{}
	for _, tool := range toolsOffered(t, srv) {
		named[tool.Name] = tool
	}
	require.Contains(t, named, "stub_book_new")
	require.Contains(t, named, "stub_kvk_zoek_naam")
	assert.Equal(t, "Find companies by trade name.", named["stub_kvk_zoek_naam"].Description)

	var zoek heldBy
	for _, signum := range srv.checkedSigna() {
		for _, held := range signum.GetSigils() {
			if signum.GetName() == "stub" && held.GetName() == "kvk_zoek_naam" {
				zoek = heldBy{signum: "stub", sigil: held, answer: signum.Answers["kvk_zoek_naam"]}
			}
		}
	}
	require.NotNil(t, zoek.sigil)
	admits := func(_ string, _ auth.Reach, next http.HandlerFunc) http.HandlerFunc { return next }
	everyone := func(string, heldBy) (auth.Reach, bool) { return auth.Reach{}, true }
	ask := func(args map[string]any) *mcp.CallToolResult {
		return overMCP(context.Background(), admits, everyone, httptest.NewRequest(http.MethodPost, "/mcp", nil), zoek, args, promise{})
	}

	answered := ask(map[string]any{"naam": "acme", "filter": map[string]any{"plaats": "Amsterdam"}})
	require.False(t, answered.IsError, textOf(t, answered))
	assert.JSONEq(t, `{"resultaten":[]}`, textOf(t, answered))
	require.Len(t, p.handed, 1)
	assert.Equal(t, "/kvk/zoek/naam", p.handed[0].GetPath())
	assert.JSONEq(t, `{"naam":"acme","filter":{"plaats":"Amsterdam"}}`, string(p.handed[0].GetBody()))
	assert.Empty(t, headerOf(p.handed[0], HeaderStoreToken), "a stranger's call was handed a store")
	assert.Empty(t, headerOf(p.handed[0], HeaderNamespace), "a stranger's call was handed a namespace")

	p.answer = &protocol.HTTPResponse{StatusCode: http.StatusNotFound, Body: []byte(`{"error":"niet in het handelsregister"}`)}
	answered = ask(map[string]any{"naam": "acme"})
	assert.True(t, answered.IsError)
	assert.Contains(t, textOf(t, answered), "niet in het handelsregister")

	_, bound := srv.answering["/api/stub/kvk/zoek/naam"]
	assert.False(t, bound, "a declared route was taken off the plugin's own HTTP route")
}

// Two methods on one path are two sigils, each named with its method, and the
// signum is served; a path with one route keeps its name.
func TestDeclaredRoutesOnOnePathAreNamedByMethod(t *testing.T) {
	signum := declaredSignum("stub", []*protocol.RouteInfo{
		{Method: http.MethodGet, Path: "/painter/coverage", Description: "Read the coverage."},
		{Method: http.MethodPut, Path: "/painter/coverage", Description: "Write the coverage."},
		{Method: http.MethodPost, Path: "/book/new", Description: "Start a booking."},
	})
	var names []string
	for _, held := range signum.GetSigils() {
		names = append(names, held.GetName())
	}
	assert.Equal(t, []string{"painter_coverage_get", "painter_coverage_put", "book_new"}, names)
	answers := map[string]sigil.Answer{}
	for _, name := range names {
		answers[name] = func(context.Context, sigil.Sent) (any, *protocol.Refusal) { return nil, nil }
	}
	require.NoError(t, sigil.Signum{Signum: signum, Answers: answers, Declared: true}.Check())
}

// A plugin that hands its own signa is served by them, and its routes make no
// second signum beside them.
func TestAPluginsOwnSignaAreServedOverItsRoutes(t *testing.T) {
	p := &sigilPlugin{
		fakePlugin: fakePlugin{name: "stub"},
		signa:      []*protocol.Signum{stubSignum("stub")},
		from:       protocol.SigilsFrom_SIGILS_FROM_SIGNA,
		routes:     []*protocol.RouteInfo{{Method: http.MethodPost, Path: "/book/new", Description: "Start a booking."}},
	}
	srv, _ := sigilServingServer(t, p)

	named := map[string]bool{}
	for _, tool := range toolsOffered(t, srv) {
		named[tool.Name] = true
	}
	assert.True(t, named["stub_read"])
	assert.False(t, named["stub_book_new"])
}

// A plugin's signum is its own: named after it and bound under /api/{plugin}/.
// One that is not is served nowhere, because a line naming a signum or a path
// would otherwise reach it on another's behalf.
func TestAPluginsSignumThatIsNotItsOwnIsNotServed(t *testing.T) {
	for name, handed := range map[string]*protocol.Signum{
		"named after another": stubSignum("staands"),
		"bound outside its paths": {Name: "stub", Sigils: []*protocol.Sigil{{
			Name: "list", Does: "Lists.", Http: &protocol.Endpoint{Method: http.MethodGet, Path: "/api/staands/everything"},
		}}},
		"bound to its root": {Name: "stub", Sigils: []*protocol.Sigil{{
			Name: "list", Does: "Lists.", Http: &protocol.Endpoint{Method: http.MethodGet, Path: "/api/stub/"},
		}}},
	} {
		t.Run(name, func(t *testing.T) {
			p := &sigilPlugin{fakePlugin: fakePlugin{name: "stub"}, from: protocol.SigilsFrom_SIGILS_FROM_SIGNA, signa: []*protocol.Signum{handed}}
			srv, _ := sigilServingServer(t, p)
			for _, signum := range srv.checkedSigna() {
				assert.NotSame(t, handed, signum.Signum, "a signum that is not the plugin's own was served")
			}
			assert.NotContains(t, srv.answering, "/api/staands/everything")
		})
	}
}

// The panel is told each sigil and who reaches it from the lines the gate is
// given, and a refused signum is told why rather than only logged.
func TestThePanelIsToldEachSigilAndWhoReachesIt(t *testing.T) {
	p := &sigilPlugin{
		fakePlugin: fakePlugin{name: "stub"},
		signa:      []*protocol.Signum{stubSignum("stub")},
		from:       protocol.SigilsFrom_SIGILS_FROM_SIGNA,
	}
	srv, _ := sigilServingServer(t, p)

	rows, refused := srv.pluginSigilRows("stub")
	assert.Empty(t, refused)
	require.Len(t, rows, 2)
	read := rows[0]
	assert.Equal(t, "stub", read.Signum)
	assert.Equal(t, "read", read.Sigil)
	assert.Equal(t, "stub_read", read.Tool)
	assert.Equal(t, http.MethodGet, read.Method)
	assert.Equal(t, "/api/stub/read", read.Path)
	assert.Equal(t, []string{"competitor"}, read.Takes[0].GetOneOf())
	for _, surface := range []string{"http", "mcp", "a2a"} {
		who := read.Reach[surface]
		assert.False(t, who.GetAnyone(), "a plugin sigil no line opens is ROOT's only, over "+surface)
		assert.Empty(t, who.GetLevels(), "a plugin sigil no line opens is ROOT's only, over "+surface)
		assert.Empty(t, who.GetRoles(), "a plugin sigil no line opens is ROOT's only, over "+surface)
	}

	holds(t, srv.pluginsSignum(), "list", &protocol.PluginsList{
		Plugins: []*protocol.PluginInfo{{Name: "stub", Sigils: rows}}})

	p.signa = []*protocol.Signum{stubSignum("staands")}
	rows, refused = srv.pluginSigilRows("stub")
	assert.Empty(t, rows)
	require.Len(t, refused, 1)
	assert.Contains(t, refused[0], "handed a signum named staands")
}

// A plugin that restarts may hand different signa, and a path no sigil is
// bound to any more is not answered as one.
func TestASigilAPluginNoLongerHandsIsNotServed(t *testing.T) {
	p := &sigilPlugin{
		fakePlugin: fakePlugin{name: "stub"},
		signa:      []*protocol.Signum{stubSignum("stub")},
		from:       protocol.SigilsFrom_SIGILS_FROM_SIGNA,
	}
	srv, _ := sigilServingServer(t, p)
	require.True(t, srv.answering["/api/stub/read"].Gates)

	p.signa = nil
	srv.ServePluginSigils()
	_, answered := srv.answering["/api/stub/read"]
	assert.False(t, answered, "a sigil the plugin no longer hands is still answered")
}

// A line naming a signum reaches its sigils wherever the plugin bound them,
// over every surface. datapunt's line is the one in the table (ADR-039).
func TestASignumTheTableNamesIsReachedBySuper(t *testing.T) {
	p := &sigilPlugin{
		fakePlugin: fakePlugin{name: "datapunt"},
		signa:      []*protocol.Signum{stubSignum("datapunt")},
		from:       protocol.SigilsFrom_SIGILS_FROM_SIGNA,
		answer:     &protocol.HTTPResponse{StatusCode: http.StatusOK, Body: []byte(`{"observed":true}`)},
	}
	srv, tokens := sigilServingServer(t, p)

	rows, refused := srv.pluginSigilRows("datapunt")
	require.Empty(t, refused)
	require.Len(t, rows, 2)
	for _, surface := range []string{"http", "mcp", "a2a"} {
		assert.ElementsMatch(t, []string{"SUPER", "TOKEN"}, rows[0].Reach[surface].Levels, "over "+surface)
	}

	w := httptest.NewRecorder()
	srv.served.ServeHTTP(w, asBearer(http.MethodGet, "/api/datapunt/read?kind=competitor", tokens[auth.LevelSuper]))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"observed":true}`, w.Body.String())
}

// "a schedule remembers who created it and where": the call's token names who
// made the call and the namespace they act in, and a run of what they
// scheduled is handed a token minted the same way, reaching that namespace.
func TestACallsTokenNamesItsCallerAndARunReachesTheirNamespace(t *testing.T) {
	p := &sigilPlugin{
		fakePlugin: fakePlugin{name: "stub"},
		signa:      []*protocol.Signum{stubSignum("stub")},
		from:       protocol.SigilsFrom_SIGILS_FROM_SIGNA,
		answer:     &protocol.HTTPResponse{StatusCode: http.StatusOK, Body: []byte(`{"observed":true}`)},
	}
	srv, tokens := sigilServingServer(t, p)
	var caller services.Caller
	var open bool
	p.during = func(req *protocol.HTTPRequest) {
		caller, open = srv.callerOf(headerOf(req, HeaderStoreToken)[0])
	}

	w := httptest.NewRecorder()
	srv.served.ServeHTTP(w, asBearer(http.MethodGet, "/api/stub/read?kind=competitor", tokens[auth.LevelRoot]))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.True(t, open, "the call's token named no caller while the call was open")
	assert.Equal(t, srv.held.ServedUniverse().Name(), caller.Namespace)

	token, done, err := srv.openRun(caller.UserID, caller.Namespace)
	require.NoError(t, err)
	reached, open := srv.storeOfCall(token)
	require.True(t, open)
	assert.Same(t, srv.held.Served(), reached, "the run reached another store than the one its caller acted in")
	ran, _ := srv.callerOf(token)
	assert.Equal(t, caller, ran)
	done()
	_, still := srv.storeOfCall(token)
	assert.False(t, still, "the run's token outlived the run")
}

// A plugin answering over HTTP is handed its caller's call, the way a sigil
// is; a stranger is handed none.
func TestAPluginOverHTTPIsHandedItsCallersCall(t *testing.T) {
	p := &sigilPlugin{fakePlugin: fakePlugin{name: "stub"}, from: protocol.SigilsFrom_SIGILS_FROM_SIGNA, signa: []*protocol.Signum{stubSignum("stub")}}
	srv, _ := sigilServingServer(t, p)

	stranger := srv.callFor(context.Background())
	_, opened := stranger.Value(callDoneKey{}).(func())
	assert.False(t, opened, "a call was opened for nobody the node admitted")

	ctx := srv.callFor(auth.WithAdmission(context.Background(), auth.Admitted(auth.LevelRoot)))
	done, opened := ctx.Value(callDoneKey{}).(func())
	require.True(t, opened, "no call was opened for an admitted caller")
	headers := map[string]string{}
	for _, h := range grpc.HeadersFor(ctx) {
		headers[h.GetName()] = h.GetValues()[0]
	}
	reached, open := srv.storeOfCall(headers[HeaderStoreToken])
	require.True(t, open, "the plugin was not handed the call's token")
	assert.Same(t, srv.held.Served(), reached)
	assert.Equal(t, srv.held.ServedUniverse().Name(), headers[HeaderNamespace])

	done()
	_, still := srv.storeOfCall(headers[HeaderStoreToken])
	assert.False(t, still, "the call's token outlived the request")
}

// A plugin that declares its routes said what it serves: each is a sigil and
// its tool, and its prefix is not offered beside them. A plugin that declares
// nothing is reached through its prefix, as before.
func TestAPluginThatDeclaresItsRoutesIsOfferedOnlyThem(t *testing.T) {
	p := &sigilPlugin{
		fakePlugin: fakePlugin{name: "stub"},
		from:       protocol.SigilsFrom_SIGILS_FROM_HTTP_ROUTES,
		routes:     []*protocol.RouteInfo{{Method: http.MethodPost, Path: "/book/new", Description: "Start a booking."}},
	}
	srv, _ := sigilServingServer(t, p)

	named := map[string]bool{}
	for _, tool := range toolsOffered(t, srv) {
		named[tool.Name] = true
	}
	assert.True(t, named["stub_book_new"], "a declared route is not a tool")
	for name := range named {
		assert.False(t, strings.HasPrefix(name, "http_api_stub"), name+" is offered beside the routes stub declared")
	}
	assert.True(t, named["http_api_other"] && named["http_api_other__path____"], "a plugin that declares nothing cannot be reached")
}

// "isnt all of it alreay owned and covered s a reachtable thing?"
//
// 「[Opus 5.5] A plugin asking a sigil over SigilService is held to the lines as every caller is:」
// 「[Opus 5.5] within the call it answers it asks as that call's caller, and without one as nobody.」
func TestAPluginAsksASigilAsTheCallerOfItsCall(t *testing.T) {
	p := &sigilPlugin{
		fakePlugin: fakePlugin{name: "stub"},
		signa:      []*protocol.Signum{stubSignum("stub")},
		from:       protocol.SigilsFrom_SIGILS_FROM_SIGNA,
		answer:     &protocol.HTTPResponse{StatusCode: http.StatusOK, Body: []byte(`{"observed":true}`)},
	}
	srv, _ := sigilServingServer(t, p)
	read := map[string]any{"kind": "competitor"}

	_, refused := srv.askedByPlugin(context.Background(), "", "stub", "read", read)
	require.NotNil(t, refused, "a plugin asking as nobody was answered a sigil only ROOT reaches")
	assert.Equal(t, sigil.NotAllowed, refused.GetWhy())

	_, refused = srv.askedByPlugin(context.Background(), "no-such-call", "stub", "read", read)
	require.NotNil(t, refused)
	assert.Equal(t, "store_token", refused.GetParam())

	token, done, err := srv.openCall(auth.Admitted(auth.LevelRoot))
	require.NoError(t, err)
	answer, refused := srv.askedByPlugin(context.Background(), token, "stub", "read", read)
	require.Nil(t, refused, "ROOT's call was refused: %v", refused)
	body, err := answerJSON(answer)
	require.NoError(t, err)
	assert.JSONEq(t, `{"observed":true}`, string(body))
	done()

	attestor, done, err := srv.openCall(auth.Admitted(auth.LevelAttestor, srv.held.ServedUniverse().Name()))
	require.NoError(t, err)
	defer done()
	_, refused = srv.askedByPlugin(context.Background(), attestor, "stub", "read", read)
	require.NotNil(t, refused, "an ATTESTOR's call reached what only ROOT reaches")
	assert.Equal(t, sigil.NotAllowed, refused.GetWhy())
}
