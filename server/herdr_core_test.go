package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/internal/herdr"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
)

// 「[Opus 5.5] fakeHC writes an hc at path whose core answers server.status as serving version,」
// 「[Opus 5.5] or, where version is empty, says it does not serve.」
func fakeHC(t *testing.T, path, version string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	answer := `{"jsonrpc":"2.0","id":1,"result":{"version":"` + version + `","pid":1}}`
	if version == "" {
		answer = `{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"the core did not start"}}`
	}
	script := "#!/bin/sh\nread -r line\nprintf '%s\\n' '" + answer + "'\n"
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
}

// "i need to not get locked out ever"
// "and for us the be able to chaneg the version while QNTX is still running"
// "switch onlt for new sessions"
// "old ones unaffectd"
func TestAVersionChosenWhileTheNodeRunsIsWhereNewSessionsStart(t *testing.T) {
	dir := t.TempDir()
	byItself := herdr.Core{HC: filepath.Join(dir, "current", "herdr-core")}
	fakeHC(t, byItself.HC, "0.1.23")
	fakeHC(t, filepath.Join(dir, "0.1.23-teranos.1", "herdr-core"), "0.1.23-teranos.1")
	fakeHC(t, filepath.Join(dir, "0.1.24", "herdr-core"), "")
	ctx := context.Background()
	var followed []herdr.Core
	h := holdingHerdr(ctx, dir, byItself, "0.1.23",
		[]herdr.Pin{{Version: "0.1.23"}, {Version: "0.1.23-teranos.1", NewSessions: true}, {Version: "0.1.24"}, {Version: "0.1.25"}},
		map[string]error{"0.1.25": os.ErrNotExist}, func(core herdr.Core) { followed = append(followed, core) })

	if err := h.choose(ctx, "0.1.23-teranos.1"); err != nil {
		t.Fatal(err)
	}
	ours := herdr.Core{HC: filepath.Join(dir, "0.1.23-teranos.1", "herdr-core"), Session: "0.1.23-teranos.1"}
	if got := h.newSessions(); got != ours {
		t.Errorf("new sessions start in %+v, want %+v", got, ours)
	}
	// 「[Opus 5.5] A core that does not serve holds no session, and is not held: one held that」
	// 「[Opus 5.5] is not heard stops every session from going on (Said.coreOf).」
	if held := h.heldCores(); len(held) != 1 || held[0] != byItself {
		t.Errorf("the core before is held, and no core that does not serve: %+v", held)
	}
	if len(followed) != 2 || followed[0] != byItself || followed[1] != ours {
		t.Errorf("every core that serves is followed, once: %+v", followed)
	}

	// 「[Opus 5.5] A version refused leaves new sessions where they started.」
	for version, says := range map[string]string{
		"0.1.24": "does not serve",
		"0.1.25": "was not fetched",
		"0.2.0":  "is not a herdr-core this build pins",
	} {
		err := h.choose(ctx, version)
		if err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("choosing %s: %v, want it refused as one that %s", version, err, says)
		}
		if got := h.newSessions(); got != ours || h.chosenVersion() != "0.1.23-teranos.1" {
			t.Errorf("after %s was refused, new sessions start in %+v (%s)", version, got, h.chosenVersion())
		}
	}

	// 「[Opus 5.5] The rollback is choosing the version before.」
	if err := h.choose(ctx, "0.1.23"); err != nil {
		t.Fatal(err)
	}
	if got := h.newSessions(); got != byItself {
		t.Errorf("rolled back, new sessions start in %+v, want the core hc reaches by itself", got)
	}
	if held := h.heldCores(); len(held) != 1 || held[0] != ours {
		t.Errorf("rolled back, the sessions started in 0.1.23-teranos.1 go on there: held %+v", held)
	}
}

// 「[Opus 5.5] rootAsksHerdr asks the herdr sigil named, as ROOT.」
func rootAsksHerdr(t *testing.T, s *QNTXServer, name string, sent sigil.Sent) (*protocol.NodeHerdr, *protocol.Refusal) {
	t.Helper()
	admitted := auth.Admitted(auth.LevelRoot)
	admitted.Identity = "root"
	asked := httptest.NewRequest(http.MethodPost, "/api/herdr", nil)
	asked = asked.WithContext(auth.WithAdmission(asked.Context(), admitted))
	answer, refused := s.herdrSignum().Answers[name](sigil.WithCaller(asked.Context(), asked), sent)
	if refused != nil {
		return nil, refused
	}
	holds(t, s.herdrSignum(), name, answer)
	return answer.(*protocol.NodeHerdr), nil
}

// "and for us the be able to chaneg the version while QNTX is still running"
// 「[Opus 5.5] ROOT chooses the version new sessions start in; the node keeps the choice, and a」
// 「[Opus 5.5] node started again reads it back.」
func TestROOTChoosesTheVersionNewSessionsStartInAndTheNodeKeepsIt(t *testing.T) {
	s, _, _ := runningNamespaceAgents(t)
	dir := t.TempDir()
	byItself := herdr.Core{HC: filepath.Join(dir, "current", "herdr-core")}
	fakeHC(t, byItself.HC, "0.1.23")
	fakeHC(t, filepath.Join(dir, "0.1.23-teranos.1", "herdr-core"), "0.1.23-teranos.1")
	pins, err := herdr.Pins()
	require.NoError(t, err)
	h := holdingHerdr(context.Background(), dir, byItself, "0.1.23", pins, map[string]error{}, func(herdr.Core) {})
	s.herdrCore = &harnessHeld{name: "herdr-core", fetched: make(chan struct{}), path: byItself.HC, herdr: h}
	close(s.herdrCore.fetched)

	am, refused := rootAsksHerdr(t, s, "am", sigil.Sent{})
	require.Nil(t, refused)
	assert.Equal(t, "0.1.23", am.GetNewSessions())
	assert.Equal(t, "0.1.23", am.GetServes())
	assert.Empty(t, am.GetChosenBy())

	am, refused = rootAsksHerdr(t, s, "use", sigil.Sent{"version": "0.1.23-teranos.1"})
	require.Nil(t, refused)
	assert.Equal(t, "0.1.23-teranos.1", am.GetNewSessions())
	assert.Equal(t, "root", am.GetChosenBy())
	assert.Equal(t, herdr.Core{HC: filepath.Join(dir, "0.1.23-teranos.1", "herdr-core"), Session: "0.1.23-teranos.1"}, s.herdrCore.newSessions())

	_, refused = rootAsksHerdr(t, s, "use", sigil.Sent{"version": "0.2.0"})
	require.NotNil(t, refused)
	assert.Equal(t, sigil.NotOneOf, refused.GetWhy())
	assert.Equal(t, "0.1.23-teranos.1", h.chosenVersion())

	kept, err := s.herdrChosen()
	require.NoError(t, err)
	assert.Equal(t, "0.1.23-teranos.1", kept.version)
	assert.Equal(t, "root", kept.by)

	// 「[Opus 5.5] The rollback is choosing the version before, and that is kept too.」
	_, refused = rootAsksHerdr(t, s, "use", sigil.Sent{"version": "0.1.23"})
	require.Nil(t, refused)
	kept, err = s.herdrChosen()
	require.NoError(t, err)
	assert.Equal(t, "0.1.23", kept.version)
}
