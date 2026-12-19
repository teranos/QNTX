package server

import (
	"github.com/teranos/QNTX/ats/types"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/reach"
)

const workerReach = `{"subjects":["REACH"],"predicates":["/api/attestations"],"contexts":["WORKER"]}`

// A reach line is written by the same hands as a grant and lands in the same
// place: system, under the word that says what it is.
func TestAReachLineIsWrittenWhereTheNodeKeepsItsOwn(t *testing.T) {
	s := rootKnowingServer(t)
	root := auth.Admitted(auth.LevelRoot, "garden")
	root.Identity = rootAccount

	rec := grants(t, s, root, workerReach)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	held := systemHolds(t, s)
	require.Len(t, held, 1)
	assert.Equal(t, []string{reach.Subject}, held[0].Subjects)
	assert.Equal(t, []string{"/api/attestations"}, held[0].Predicates)
	assert.Equal(t, []string{"WORKER"}, held[0].Contexts)
	assert.Equal(t, []string{rootAccount}, held[0].Actors)

	runtime := s.runtime()
	require.Len(t, runtime.Lines, 1)
	assert.Equal(t, []string{"WORKER"}, runtime.Lines[0].Roles)
	assert.Equal(t, rootAccount, runtime.Lines[0].Actor)
}

// A public registration cannot write one, and the refusal says REACH.
func TestAPublicRegistrationCannotWriteAReachLine(t *testing.T) {
	s := rootKnowingServer(t)

	rec := grants(t, s, auth.Admitted(auth.LevelPublicRegistration, "garden"), workerReach)

	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), reach.Subject)
}

// The const is the floor. A line opening the node's own path to a level is
// refused before it is stored, with the path named; one naming ROOT likewise.
func TestAReachLineNamingALevelIsRefusedAtTheDoor(t *testing.T) {
	s := rootKnowingServer(t)
	root := auth.Admitted(auth.LevelRoot, "garden")
	root.Identity = rootAccount

	rec := grants(t, s, root, `{"subjects":["REACH"],"predicates":["/api/config"],"contexts":["SUPER"]}`)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "/api/config")

	rec = grants(t, s, root, `{"subjects":["REACH"],"predicates":["/api/config"],"contexts":["ROOT"]}`)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "ROOT")
	assert.Empty(t, systemHolds(t, s), "a refused line was stored")
}

// A plugin's sigil is opened to a level at runtime, so the compiled table
// names no plugin.
func TestAPluginsSigilIsOpenedToALevelAtRuntime(t *testing.T) {
	s := rootKnowingServer(t)
	s.pluginRoutes.Store("hello-world", true)
	root := auth.Admitted(auth.LevelRoot, "garden")
	root.Identity = rootAccount

	rec := grants(t, s, root, `{"subjects":["REACH"],"predicates":["hello-world"],"contexts":["SUPER"]}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rec = grants(t, s, root, `{"subjects":["REACH"],"predicates":["hello-world:greet"],"contexts":["ATTESTOR"]}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
}

// "this is for plugin routes, the runtime configurable part, the reach table
// remains static"
func TestPublicRegistrationIsOpenedOnAPluginRouteAndNowhereElse(t *testing.T) {
	s := rootKnowingServer(t)
	s.pluginRoutes.Store("hello-world", true)
	root := auth.Admitted(auth.LevelRoot, "garden")
	root.Identity = rootAccount

	rec := grants(t, s, root, `{"subjects":["REACH"],"predicates":["/api/staands"],"contexts":["PUBLIC_REGISTRATION"]}`)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "/api/staands")
	assert.Empty(t, systemHolds(t, s), "a line opening the node's own path was stored")

	rec = grants(t, s, root, `{"subjects":["REACH"],"predicates":["/api/hello-world/{path...}"],"contexts":["PUBLIC_REGISTRATION"]}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
}

// A plugin's paths are the routes the node offers it and any literal path
// under /api/{name}/, of a plugin that is loaded, and nothing else.
func TestAPluginRouteIsOneTheNodeOffersAPlugin(t *testing.T) {
	s := bareNode()
	s.pluginRoutes.Store("hello-world", true)

	for _, path := range []string{"/api/hello-world", "/api/hello-world/{path...}", "/ws/hello-world", "/api/hello-world/book/new",
		"hello-world", "hello-world:greet", "mcp:hello-world", "http:hello-world:greet"} {
		assert.True(t, s.pluginRoute(path), path)
	}
	for _, path := range []string{"/api/staands", "/api/", "/ws/", "/i/standing", "/api/other/{path...}",
		"/api/other/book/new", "/api/hello-world/{id}", "/api/hello-world/a b", "/ws/hello-world/x",
		"staands", "staands:metrics", "mcp:other:greet", "", "mcp:"} {
		assert.False(t, s.pluginRoute(path), path)
	}
}

// "why is not a single session unerstanfing i want to use ag and my fingerprint for this"
//
// 「[Opus 5.5] A subsystem linked into this build answers its routes as the node's own,」
// 「[Opus 5.5] and the compiled table names few of them. A line the person approved in ag」
// 「[Opus 5.5] opens one of them to a level as it opens a plugin's.」
func TestALinkedSubsystemsRouteIsOneARuntimeLineOpens(t *testing.T) {
	s, _ := linkedServer(t)
	for _, path := range []string{"/api/fake/ping", "/api/fake", "fake", "fake:ping", "http:fake:ping", "mcp:fake:ping"} {
		assert.True(t, s.pluginRoute(path), path)
	}
	for _, path := range []string{"/api/staands", "staands:metrics", "/api/other/ping", "http:other:ping"} {
		assert.False(t, s.pluginRoute(path), path)
	}
}

// `by` is read at the write. A reach line says COORDINATOR may grant WORKER;
// once the node serves it, a coordinator in garden grants WORKER in garden, a
// worker cannot, and a coordinator cannot grant in orchard.
func TestByIsReadAtTheWrite(t *testing.T) {
	s := rootKnowingServer(t)
	s.answering = map[string]reach.Answering{}
	for _, path := range reach.Paths() {
		s.answer(path, func(http.ResponseWriter, *http.Request) {})
	}
	s.answer("/api/attestations", s.handleCreateAttestation)
	served, _, err := reach.Open(s.answering, s.wrapping(), s.runtime())
	require.NoError(t, err)
	s.served = served

	root := auth.Admitted(auth.LevelRoot, "garden")
	root.Identity = rootAccount
	require.Equal(t, http.StatusCreated, grants(t, s, root,
		`{"subjects":["REACH"],"predicates":["/api/attestations"],"contexts":["WORKER"],"actors":["ROOT","COORDINATOR"]}`).Code)
	assert.Equal(t, []string{"ROOT", "COORDINATOR"}, s.served.Granters("WORKER"))

	coordinator := auth.Admitted(auth.LevelPublicRegistration, "garden")
	coordinator = auth.Holding(coordinator, "COORDINATOR")
	rec := grants(t, s, coordinator, workerGrant)
	assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	worker := auth.Holding(auth.Admitted(auth.LevelPublicRegistration, "garden"), "WORKER")
	rec = grants(t, s, worker, workerGrant)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	elsewhere := auth.Holding(auth.Admitted(auth.LevelPublicRegistration, "orchard"), "COORDINATOR")
	rec = grants(t, s, elsewhere, workerGrant)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
}

// A word line is ROOT's to write and is read back as what a role may say. A
// READ line without `all` reads the reader's own rows. A worker holding
// WORKER then writes visit:done and not visit:assigned, and signs as the
// route they came in by.
func TestTheWordsARoleMaySayAreLinesToo(t *testing.T) {
	s := rootKnowingServer(t)
	s.authHandler.SetRoleReader(roleLines{s: s})
	root := auth.Admitted(auth.LevelRoot, "garden")
	root.Identity = rootAccount

	rec := grants(t, s, auth.Admitted(auth.LevelPublicRegistration, "garden"),
		`{"subjects":["WRITE"],"predicates":["visit:done"],"contexts":["WORKER"]}`)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	require.Equal(t, http.StatusCreated, grants(t, s, root,
		`{"subjects":["WRITE"],"predicates":["visit:done"],"contexts":["WORKER"]}`).Code)
	require.Equal(t, http.StatusCreated, grants(t, s, root,
		`{"subjects":["READ"],"predicates":["visit:assigned","visit:done"],"contexts":["WORKER"]}`).Code)
	require.Equal(t, http.StatusCreated, grants(t, s, root, workerGrant).Code)

	words := s.authHandler.WordsOf([]string{"WORKER"})
	assert.Equal(t, []string{"visit:done"}, words.Write)
	assert.Equal(t, []string{"visit:assigned", "visit:done"}, words.Read)
	assert.False(t, words.All, "no line said all, so the read is the worker's own")

	// The test node serves default alone, so the worker acts there.
	worker := auth.Holding(auth.Admitted(auth.LevelPublicRegistration, auth.NamespaceDefault()), "WORKER")
	worker.Identity = gardenerRoute
	worker = auth.Saying(worker, words)
	rec = grants(t, s, worker, `{"subjects":["pond"],"predicates":["visit:done"],"contexts":["default"]}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rec = grants(t, s, worker, `{"subjects":["pond"],"predicates":["visit:assigned"],"contexts":["default"]}`)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	written, err := s.held.Served().GetAttestations(ats.AttestationFilter{TimeStart: types.Unbounded(), TimeEnd: types.Unbounded(), Predicates: []string{"visit:done"}, Limit: 10})
	require.NoError(t, err)
	require.Len(t, written, 1)
	assert.Equal(t, []string{gardenerRoute}, written[0].Actors, "a person holding a role signs as the route they came in by")
}

// Nothing reaches more after this phase. A line grants WORKER a path, and a
// public registration holding nothing is refused there as before: a role on a
// row is not a role on an admission.
func TestALineOnARowIsNotARoleOnAnAdmission(t *testing.T) {
	s := rootKnowingServer(t)
	root := auth.Admitted(auth.LevelRoot, "garden")
	root.Identity = rootAccount
	require.Equal(t, http.StatusCreated, grants(t, s, root, workerReach).Code)

	rec := grants(t, s, auth.Admitted(auth.LevelPublicRegistration, "garden"),
		`{"subjects":["golem"],"predicates":["visit:done"],"contexts":["garden"]}`)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
}

// "122 live on k-stack"
// 「[Opus 5.5] A line naming a linked subsystem's sigil, or a path of one, is answered by the」
// 「[Opus 5.5] node, never handed to a plugin: on k each press of REACH is」
// 「[Opus 5.5] 'http:provenance:pulls' of SUPER panicked, `parsing "http:provenance:pulls":」
// 「[Opus 5.5] host/path missing /` (2026-11-29 12:40), and q said k did not answer.」
func TestALinedLinkedSigilIsNotAnsweredAsAPluginPath(t *testing.T) {
	s, _ := linkedServer(t)
	runtime := reach.Runtime{Lines: []reach.Line{{
		Paths: []string{"http:fake:ping", "fake:ping", "/api/fake"}, Roles: []string{"SUPER"}, Actor: rootAccount, At: time.Now(),
	}}}
	assert.NotPanics(t, func() { s.answerLinedPluginPaths(runtime) })
	for _, path := range []string{"http:fake:ping", "fake:ping", "/api/fake"} {
		_, handed := s.answering[path]
		assert.False(t, handed, path+" was handed to a plugin")
	}
}
