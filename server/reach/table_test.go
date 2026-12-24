package reach

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/server/auth"
)

// The table the node ships with reads. It is parsed at startup, and a node
// whose table does not read does not start.
func TestTheTableReads(t *testing.T) {
	_, err := readReaches(tablet)
	require.NoError(t, err)
}

// A path is case-sensitive and an attestation subject is not. The parser
// uppercases subjects, so a line has to give back the path as written.
func TestAPathKeepsItsCase(t *testing.T) {
	granted, err := readReaches(tablet)
	require.NoError(t, err)

	_, said := granted["/.well-known/did.json"]
	assert.True(t, said, "the path came back uppercased")
}

// "similar to ROOT yes, but SUPER can only list and read". The table lets
// SUPER onto the token and User routes and nobody else; that a token mints,
// revokes and switches nothing is the handler's session gate, held by the
// auth package's own tests.
func TestSuperReachesTokensAndUsers(t *testing.T) {
	granted, err := readReaches(tablet)
	require.NoError(t, err)

	for _, path := range []string{"/auth/tokens", "/auth/tokens/", "/auth/users", "/auth/users/"} {
		row, said := granted[path]
		require.True(t, said, path+" is granted to nobody at all")
		assert.False(t, row.anyone, path+" is served without asking who is calling")
		assert.Equal(t, []auth.Level{auth.LevelSuper}, row.reach.Beyond(), path+" lets in the wrong levels besides ROOT")
	}
}

// SUPER owns namespaces and creates them (ADR-027).
func TestTheTableSaysWhoReachesTheNamespaces(t *testing.T) {
	granted, err := readReaches(tablet)
	require.NoError(t, err)

	// The list and the making of one, then the switch on one and its ending.
	// Both are named, so dropping the second is a failing test rather than a
	// route nobody reaches.
	for _, path := range []string{"/api/namespaces", "/api/namespaces/{name}",
		"/api/namespaces/{name}/disable", "/api/namespaces/{name}/enable",
		"/api/namespaces/{name}/store"} {
		row, said := granted[path]
		require.True(t, said, path+" is granted to nobody at all")
		assert.False(t, row.anyone, path+" is served without asking who is calling")
		assert.Equal(t, []auth.Level{auth.LevelSuper}, row.reach.Beyond(),
			"ROOT reaches everything; SUPER is the one this line has to name")
	}
}

// "the canvas becomes reachable to whoever the namespace is for": every canvas
// path lets the namespace's people through the gate, and which canvas each
// may act on is the canvas's owners' to say (element/handlers). A token is a
// machine, and draws no canvas.
func TestTheCanvasIsReachedByWhoeverTheNamespaceIsFor(t *testing.T) {
	granted, err := readReaches(tablet)
	require.NoError(t, err)

	for _, path := range []string{
		"/api/canvas", "/api/canvases", "/api/canvases/",
		"/api/canvas/elements", "/api/canvas/elements/",
		"/api/canvas/compositions", "/api/canvas/compositions/",
		"/api/canvas/minimized-windows", "/api/canvas/minimized-windows/",
	} {
		row, said := granted[path]
		require.True(t, said, path+" is granted to nobody at all")
		assert.False(t, row.anyone, path+" is served without asking who is calling")
		assert.Equal(t, []auth.Level{auth.LevelSuper, auth.LevelAttestor, auth.LevelPublicRegistration, auth.LevelUser}, row.reach.Beyond(),
			path+" lets in the wrong levels besides ROOT")
	}
}

// Emptying default is the one place data leaves, so SUPER reaching the rest of
// the namespace routes must not carry it here.
func TestTheTableKeepsNukingToRoot(t *testing.T) {
	granted, err := readReaches(tablet)
	require.NoError(t, err)

	row, said := granted["/api/namespaces/default/nuke"]
	require.True(t, said, "nuking is granted to nobody at all")
	assert.False(t, row.anyone, "nuking is served without asking who is calling")
	assert.Empty(t, row.reach.Beyond(),
		"ROOT reaches everything; naming anyone else here hands them the one place data leaves")
}

// Logging in cannot ask you to be logged in, and that is a line rather than an
// absence of one.
func TestTheCeremonyIsGrantedToAnyone(t *testing.T) {
	granted, err := readReaches(tablet)
	require.NoError(t, err)

	for _, path := range []string{"/auth/login", "/auth/login/begin", "/auth/laye/verify", "/auth/elsewhere", "/auth/elsewhere/back"} {
		row, said := granted[path]
		require.True(t, said, path+" is granted to nobody at all")
		assert.True(t, row.anyone, path+" asks who is calling before letting them log in")
	}
}

// A node asking about a token holds no session. Unlined, introspection was
// ROOT's and no node could ever ask.
func TestANodeAsksWithoutASession(t *testing.T) {
	granted, err := readReaches(tablet)
	require.NoError(t, err)

	row, said := granted["/auth/introspect"]
	require.True(t, said, "/auth/introspect is granted to nobody at all")
	assert.True(t, row.anyone, "/auth/introspect asks a node for a session it cannot hold")
}

// Whoever is logged in may see the User the node resolved them to, and a
// stranger gets the table's refusal rather than a 200 with nothing in it.
func TestWhoeverIsLoggedInReachesTheirOwnUser(t *testing.T) {
	granted, err := readReaches(tablet)
	require.NoError(t, err)

	row, said := granted["/i/"]
	require.True(t, said, "/i/ is granted to nobody at all")
	assert.False(t, row.anyone, "/i/ answers a stranger")
	assert.ElementsMatch(t,
		[]auth.Level{auth.LevelSuper, auth.LevelToken, auth.LevelAttestor, auth.LevelPublicRegistration, auth.LevelUser},
		row.reach.Beyond(),
		"ROOT reaches everything; every other rung that logs in has to be named")
}

// A plugin's sigils are ROOT's until a line names them. The line names the
// signum rather than a path, so it is about its sigils over every surface and
// goes on no mux (ReachingSigil, routesIn).
func TestASignumIsNamedForSuper(t *testing.T) {
	granted, err := readReaches(tablet)
	require.NoError(t, err)

	row, said := granted["datapunt"]
	require.True(t, said, "no line names the datapunt signum")
	assert.False(t, row.anyone, "datapunt is served without asking who is calling")
	assert.ElementsMatch(t, []auth.Level{auth.LevelSuper, auth.LevelToken}, row.reach.Beyond())
	assert.NotContains(t, sorted(routesIn(granted)), "datapunt", "a signum was read as a route")
}

// "it doesn thave access to it's ow staand pixel yet"
//
// 「[Opus 5.6] A namespace's agent holds a token: it reads stands over every surface, and makes or takes down none.」
func TestATokenReadsStaandsAndChangesNone(t *testing.T) {
	granted, err := readReaches(tablet)
	require.NoError(t, err)
	served := &Served{}
	served.rows.Store(&granted)

	paths := map[string]string{"list": "/api/staands", "metrics": "/api/staands/metrics",
		"activity": "/api/staands/activity", "visits": "/api/staands/visits"}
	for _, surface := range []string{OverHTTP, OverMCP} {
		for read, path := range paths {
			reaching, anyone := served.ReachingSigil(surface, "staands", read, path)
			assert.False(t, anyone, read+" is served without asking who is calling")
			assert.ElementsMatch(t, []auth.Level{auth.LevelSuper, auth.LevelToken}, reaching.Beyond(), read+" over "+surface)
		}
		for _, change := range []string{"create", "take-down"} {
			reaching, _ := served.ReachingSigil(surface, "staands", change, "/api/staands")
			assert.Equal(t, []auth.Level{auth.LevelSuper}, reaching.Beyond(), change+" over "+surface)
		}
	}
}

// SUPER brought plugins up and down through the '/api/plugins/' prefix line.
// The actions are sigils now, and SUPER reaches them by name.
func TestSuperReachesThePluginActions(t *testing.T) {
	granted, err := readReaches(tablet)
	require.NoError(t, err)
	served := &Served{}
	served.rows.Store(&granted)

	for _, action := range []string{"pause", "resume", "restart", "enable", "disable"} {
		for _, surface := range []string{OverHTTP, OverMCP} {
			reaching, anyone := served.ReachingSigil(surface, "plugins", action, "/api/plugins/{name}/"+action)
			assert.False(t, anyone, action+" is served without asking who is calling")
			assert.Equal(t, []auth.Level{auth.LevelSuper}, reaching.Beyond(), action+" over "+surface)
		}
	}
}

// A line that does not read is a lie about what the node serves.
func TestALineThatDoesNotReadIsRefused(t *testing.T) {
	for _, line := range []string{
		"REACH is '/pond'",                                    // names no level
		"REACH is '/pond' of NOBODY",                          // not a level
		"GRANT is '/pond' of ROOT",                            // not this file's claim
		"REACH is '/pond' of ROOT\nREACH is '/pond' of SUPER", // twice
		"REACH is '/pond' of ROOT by somebody",                // by means nothing yet
	} {
		_, err := readReaches(line)
		assert.Error(t, err, line)
	}
}

// A compiled grant naming a path nothing answers stops the node.
func TestAGrantToNowhereIsRefused(t *testing.T) {
	granted, err := readReaches("REACH is '/pond' of ROOT")
	require.NoError(t, err)

	_, _, _, err = build(granted, granted, map[string]Answering{}, plainly())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "/pond")
}

// A runtime line on a path nothing answers — a plugin the node does not run
// now — is not served and is said, and the node serves the rest.
func TestARuntimeLineToNowhereIsNotServedAndSaid(t *testing.T) {
	compiled, err := readReaches("REACH is '/pond' of ROOT")
	require.NoError(t, err)
	granted, err := readReaches("REACH is '/pond' of ROOT")
	require.NoError(t, err)
	addRuntime(granted, Runtime{Lines: []Line{{Paths: []string{"/api/cleanAPI/coverage"}, Roles: []string{"WORKER"}}}})

	mux, _, unanswered, err := build(routesIn(granted), compiled, map[string]Answering{
		"/pond": {Handler: func(http.ResponseWriter, *http.Request) {}},
	}, plainly())
	require.NoError(t, err)
	assert.Equal(t, []string{"/api/cleanAPI/coverage"}, unanswered)

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/pond", nil))
	assert.Equal(t, http.StatusOK, w.Code, "the node stopped serving what it answers")
}

// A handler no line names is ROOT's and nobody else's. It is served, behind a
// gate that admits no level beside ROOT, and reported.
func TestAHandlerNoLineNamesIsRoots(t *testing.T) {
	granted, err := readReaches("REACH is '/pond' of ROOT SUPER")
	require.NoError(t, err)

	answering := map[string]Answering{
		"/pond":        {Handler: func(http.ResponseWriter, *http.Request) {}},
		"/pond/keeper": {Handler: func(http.ResponseWriter, *http.Request) {}},
	}
	gated := map[string]auth.Reach{}
	with := plainly()
	with.Gate = func(_ string, re auth.Reach, h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			gated[r.URL.Path] = re
			h(w, r)
		}
	}
	mux, unnamed, _, err := build(granted, granted, answering, with)
	require.NoError(t, err)

	assert.Equal(t, []string{"/pond/keeper"}, unnamed)

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/pond/keeper", nil))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Empty(t, gated["/pond/keeper"].Beyond(), "an unnamed path admitted a level beside ROOT")

	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/pond", nil))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, []auth.Level{auth.LevelSuper}, gated["/pond"].Beyond())
}

// What is served says who reaches a path, so something that answers without a
// request of its own, a tool call on a sigil, is put behind the same gate with
// the same row. A path no line names is ROOT's and nobody else's there too.
func TestWhatIsServedSaysWhoReachesAPath(t *testing.T) {
	granted, err := readReaches("REACH is '/pond' of ROOT SUPER\nREACH is '/door' of ANYONE")
	require.NoError(t, err)
	served := &Served{}
	served.rows.Store(&granted)

	reaching, anyone := served.Reaching("/pond")
	assert.False(t, anyone)
	assert.Equal(t, []auth.Level{auth.LevelSuper}, reaching.Beyond())

	_, anyone = served.Reaching("/door")
	assert.True(t, anyone)

	reaching, anyone = served.Reaching("/pond/keeper")
	assert.False(t, anyone, "a path no line names was served without asking")
	assert.Empty(t, reaching.Beyond(), "a path no line names admitted a level beside ROOT")

	reaching, anyone = (&Served{}).Reaching("/pond")
	assert.False(t, anyone)
	assert.Empty(t, reaching.Beyond(), "nothing is open yet, and somebody beside ROOT was admitted")
}

// A line names a path, or what is reached by name (ADR-039): a signum, one of
// its sigils, or either over one surface. Every line about a sigil counts, so
// who reaches it over a surface is whoever any of them admits, and a line
// about one surface says nothing of another.
func TestALineNamesASigilASignumOrEitherOverOneSurface(t *testing.T) {
	granted, err := readReaches(
		"REACH is '/api/staands/metrics' of ROOT SUPER\n" +
			"REACH is 'staands' of ROOT TOKEN\n")
	require.NoError(t, err)
	addRuntime(granted, Runtime{Lines: []Line{
		{Paths: []string{"mcp:staands:metrics"}, Roles: []string{"ANALYST"}, Actor: "root", At: time.Now()},
		{Paths: []string{"staands:visits"}, Roles: []string{"AUDITOR"}, Actor: "root", At: time.Now()},
	}})
	served := &Served{}
	served.rows.Store(&granted)

	overMCP, anyone := served.ReachingSigil("mcp", "staands", "metrics", "/api/staands/metrics")
	assert.False(t, anyone)
	assert.ElementsMatch(t, []auth.Level{auth.LevelSuper, auth.LevelToken}, overMCP.Beyond(),
		"the path's line and the signum's both count")
	assert.Equal(t, []string{"ANALYST"}, overMCP.Roles())

	overHTTP, _ := served.ReachingSigil("http", "staands", "metrics", "/api/staands/metrics")
	assert.Empty(t, overHTTP.Roles(), "a line about MCP let a role in over HTTP")

	visits, _ := served.ReachingSigil("mcp", "staands", "visits", "/api/staands/visits")
	assert.Equal(t, []string{"AUDITOR"}, visits.Roles(), "a line naming the sigil holds over every surface")
	assert.NotContains(t, visits.Roles(), "ANALYST", "a line about one sigil let a role into another")
}

// A path sigils are bound to is gated a sigil at a time by what answers there,
// with every line about each sigil. The mux does not gate it again with the
// path's line alone, which would turn away somebody a line about the sigil
// lets in. Everything else a request passes on the way in is still passed.
func TestWhatGatesItselfIsNotGatedByThePathsLineToo(t *testing.T) {
	granted, err := readReaches("REACH is '/pond' of ROOT\nREACH is '/stands' of ROOT")
	require.NoError(t, err)

	var gated, passed []string
	with := plainly()
	with.Gate = func(path string, _ auth.Reach, h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			gated = append(gated, path)
			h(w, r)
		}
	}
	with.Asked = func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			passed = append(passed, r.URL.Path)
			h(w, r)
		}
	}
	mux, _, _, err := build(granted, granted, map[string]Answering{
		"/pond":   {Handler: func(http.ResponseWriter, *http.Request) {}},
		"/stands": {Handler: func(http.ResponseWriter, *http.Request) {}, Gates: true},
	}, with)
	require.NoError(t, err)

	mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/pond", nil))
	mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/stands", nil))

	assert.Equal(t, []string{"/pond"}, gated, "the mux gated a path that gates itself")
	assert.Equal(t, []string{"/pond", "/stands"}, passed, "a path that gates itself skipped the rest of the way in")
}

// A line that names a sigil is about who reaches it and is not a route: only a
// path goes on the mux, so a named line nothing answers on does not stop the
// node the way a path nothing answers on does.
func TestANamedLineIsNotARoute(t *testing.T) {
	granted, err := readReaches("REACH is '/pond' of ROOT\nREACH is 'staands:metrics' of ROOT SUPER")
	require.NoError(t, err)

	routes := routesIn(granted)
	assert.Contains(t, routes, "/pond")
	assert.NotContains(t, routes, "staands:metrics")

	_, _, _, err = build(routes, routes, map[string]Answering{
		"/pond": {Handler: func(http.ResponseWriter, *http.Request) {}},
	}, plainly())
	require.NoError(t, err)
}

// plainly is the wrapping with nothing in it, so a test measures the grant and
// not the rate limiter.
func plainly() Wrapping {
	same := func(h http.HandlerFunc) http.HandlerFunc { return h }
	return Wrapping{
		Gate:     func(_ string, _ auth.Reach, h http.HandlerFunc) http.HandlerFunc { return h },
		Anyone:   same,
		Asked:    same,
		Upgraded: same,
	}
}

// A2A is a surface like the other two (ADR-039): a line about a2a lets a role
// reach a signum over A2A and says nothing of HTTP or MCP, and a line about
// another surface says nothing of A2A.
func TestALineAboutA2AIsAboutA2AAlone(t *testing.T) {
	// What reach grant writes, read back the way the node reads it.
	written, err := ReadLine([]string{Subject}, []string{OverA2A + ":staands"}, []string{"agent"}, []string{"root"}, time.Now())
	require.NoError(t, err)
	assert.Equal(t, []string{"a2a:staands"}, written.Paths)
	assert.Empty(t, written.Unopenable(nil), "a line naming a role over A2A was refused")

	granted, err := readReaches("REACH is '/api/staands' of ROOT\n")
	require.NoError(t, err)
	addRuntime(granted, Runtime{Lines: []Line{
		{Paths: []string{OverA2A + ":staands"}, Roles: []string{"AGENT"}, Actor: "root", At: time.Now()},
		{Paths: []string{OverMCP + ":staands:list"}, Roles: []string{"ANALYST"}, Actor: "root", At: time.Now()},
	}})
	served := &Served{}
	served.rows.Store(&granted)

	overA2A, anyone := served.ReachingSigil(OverA2A, "staands", "list", "/api/staands")
	assert.False(t, anyone)
	assert.Equal(t, []string{"AGENT"}, overA2A.Roles(), "the a2a line did not let its role in over A2A")

	for _, surface := range []string{OverHTTP, OverMCP} {
		other, _ := served.ReachingSigil(surface, "staands", "list", "/api/staands")
		assert.NotContains(t, other.Roles(), "AGENT", "a line about A2A let a role in over %s", surface)
	}
}
