package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
)

// "yes, because I should be running on my laye, me being myself as my own operator with my own agents."
// "i see, first of all, that should be me, and second of all, LGI also should get one, but it should be it's own namespace"

// 「[Opus 5.6] aLaye is a laye that has one thing waiting for the agent called called, and says where it was asked.」
func aLaye(t *testing.T, called, id string) (string, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var asked []string
	laye := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.URL.Path)
		mu.Unlock()
		if r.URL.Path == connectorSaidPath {
			_, _ = io.WriteString(w, `{"task":{"id":"at-`+called+`"}}`)
			return
		}
		one := map[string]any{"to": called, "did": "did:key:z6Mk" + called, "waiting": []any{map[string]any{"from": "x", "says": "y", "id": id}}}
		assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{"collected": []any{one}}))
	}))
	t.Cleanup(laye.Close)
	return laye.URL, func() []string {
		mu.Lock()
		defer mu.Unlock()
		taken := asked
		asked = nil
		return taken
	}
}

func TestWhatIsSaidIsCollectedAtTheLayeOfItsNamespace(t *testing.T) {
	srv, _, _ := nodeAgentOverA2A(t, "")
	front, atFront := aLaye(t, "Front", "1")
	persons, atPersons := aLaye(t, "Persons", "1")
	lgi, atLGI := aLaye(t, "LGI", "1")
	srv.deps.cfg.Laye.Origin, srv.deps.cfg.Laye.Person = front+"/", persons
	srv.deps.cfg.Laye.Namespaces = map[string]string{"laye": lgi}

	in := func(namespaces ...string) context.Context {
		return auth.WithAdmission(context.Background(), auth.Admission{Namespaces: namespaces, Identity: rootAccount})
	}
	says := func(ctx context.Context) {
		at, _ := srv.layeOf(ctx)
		_, err := srv.handToLayeAs(ctx, layeSaid{To: "Slate", FromDID: "did:key:zC", Says: "hi", at: at})
		require.NoError(t, err)
	}
	said := []string{connectorSaidPath}
	says(in("Laye"))
	assert.Equal(t, [][]string{nil, nil, said}, [][]string{atFront(), atPersons(), atLGI()}, "the namespace laye has its own")
	says(in("Clean"))
	assert.Equal(t, [][]string{nil, said, nil}, [][]string{atFront(), atPersons(), atLGI()}, "every other is the person's")
	says(in())
	assert.Equal(t, [][]string{nil, said, nil}, [][]string{atFront(), atPersons(), atLGI()}, "who names no namespace is the person")

	// 「[Opus 5.6] Where they act, and not each place they may act in.」
	says(in("clean", "laye"))
	assert.Equal(t, [][]string{nil, said, nil}, [][]string{atFront(), atPersons(), atLGI()}, "who may act in two and stands in neither")
	says(auth.WithAdmission(context.Background(), auth.Admitted(auth.LevelRoot, "clean", "laye")))
	assert.Equal(t, [][]string{nil, said, nil}, [][]string{atFront(), atPersons(), atLGI()}, "a key that acts in clean")
	says(auth.WithAdmission(context.Background(), auth.Admitted(auth.LevelRoot, "laye", "clean")))
	assert.Equal(t, [][]string{nil, nil, said}, [][]string{atFront(), atPersons(), atLGI()}, "a key that acts in laye")

	assert.Equal(t, []string{persons, front}, srv.layesFor(in()), "a key to admit waits at the laye in front")
	assert.Equal(t, []string{lgi}, srv.layesFor(in("laye")), "nothing crosses")

	// 「[Opus 5.6] A node that names only the laye in front of it is as it was.」
	srv.deps.cfg.Laye.Person, srv.deps.cfg.Laye.Namespaces = "", nil
	assert.Equal(t, []string{front}, srv.layesFor(in("laye")))
	says(in("laye"))
	assert.Equal(t, said, atFront())
}

func TestAPressGoesToTheLayeItWaitsAt(t *testing.T) {
	srv, _, _ := nodeAgentOverA2A(t, "")
	front, atFront := aLaye(t, "Front", "1")
	persons, atPersons := aLaye(t, "Persons", "1")
	srv.deps.cfg.Laye.Origin, srv.deps.cfg.Laye.Person = front, persons

	got, refused := askCollected(t, srv, asAPerson(), "list", sigil.Sent{})
	require.Nil(t, refused, refused.GetSays())
	require.Len(t, got.GetCollected(), 2)
	assert.Equal(t, []string{"Front", "Persons"}, []string{got.GetCollected()[0].GetTo(), got.GetCollected()[1].GetTo()})
	atFront()
	atPersons()

	_, refused = askCollected(t, srv, asAPerson(), "later", sigil.Sent{"to": "Front"})
	require.Nil(t, refused, refused.GetSays())
	assert.Contains(t, atFront(), collectedForPath+"/later")
	assert.NotContains(t, atPersons(), collectedForPath+"/later")
	_, refused = askCollected(t, srv, asAPerson(), "release", sigil.Sent{"to": "Persons"})
	require.Nil(t, refused, refused.GetSays())
	assert.Contains(t, atPersons(), collectedForPath+"/release")
	assert.NotContains(t, atFront(), collectedForPath+"/release")
}

// 「[Opus 5.6] The same agent may have something waiting at both: what is pressed is what goes.」
func TestAPressOnAThingGoesToTheLayeThatKeepsIt(t *testing.T) {
	srv, _, _ := nodeAgentOverA2A(t, "")
	front, atFront := aLaye(t, "Slate", "f1")
	persons, atPersons := aLaye(t, "Slate", "p1")
	srv.deps.cfg.Laye.Origin, srv.deps.cfg.Laye.Person = front, persons

	_, refused := askCollected(t, srv, asAPerson(), "release", sigil.Sent{"to": "Slate", "ids": "f1"})
	require.Nil(t, refused, refused.GetSays())
	assert.Contains(t, atFront(), collectedForPath+"/release")
	assert.NotContains(t, atPersons(), collectedForPath+"/release")
	_, refused = askCollected(t, srv, asAPerson(), "cancel", sigil.Sent{"to": "Slate", "id": "p1"})
	require.Nil(t, refused, refused.GetSays())
	assert.Contains(t, atPersons(), collectedForPath+"/cancel")
	assert.NotContains(t, atFront(), collectedForPath+"/cancel")

	// 「[Opus 5.6] Named by neither, it is not guessed at; and what was drawn says which it is.」
	atFront()
	atPersons()
	_, refused = askCollected(t, srv, asAPerson(), "release", sigil.Sent{"to": "Slate"})
	require.NotNil(t, refused)
	assert.Contains(t, refused.GetSays(), front)
	assert.Contains(t, refused.GetSays(), persons)
	assert.NotContains(t, append(atFront(), atPersons()...), collectedForPath+"/release")
	_, refused = askCollected(t, srv, asAPerson(), "release", sigil.Sent{"to": "Slate", "drawn": drawnOf([]collectedSaid{{ID: "f1", Says: "y"}})})
	require.Nil(t, refused, refused.GetSays())
	assert.Contains(t, atFront(), collectedForPath+"/release")
	assert.NotContains(t, atPersons(), collectedForPath+"/release")
}
