package server

import (
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"

	answering "github.com/teranos/QNTX/internal/answered"
)

// "An error belongs to whoever's intention failed."
//
// 「[Opus 5.5] A follow this node could not dispatch is this node's: its follow, its token. It was」
// 「[Opus 5.5] only logged, and Sentry filtered the line's error, so nobody read why q and k had」
// 「[Opus 5.5] not been dispatched since 2026-12-13. It is kept as an Error, with GitHub's words.」
func TestAFollowNotDispatchedIsKeptAsThisNodesErrorWithWhatGitHubSaid(t *testing.T) {
	s := githubKnowingServer(t)
	require.NoError(t, s.nodeRecords().SetGitHub(rootAccount, GitHubSettings{Enabled: false}))

	var mu sync.Mutex
	var made []errors.Error
	answering.KeepWith(func(e errors.Error, _ string) { mu.Lock(); made = append(made, e); mu.Unlock() })
	t.Cleanup(func() { answering.KeepWith(nil) })

	f := GitHubFollow{Repo: "github.com/teranos/QNTX", Branch: "main", Dispatches: "github.com/sbvh-nl/q.sbvh.nl",
		Workflow: "deploy.yml", Ref: "master", Enabled: true}
	s.gh().dispatchFollow(f, "abc123", zap.NewNop().Sugar())

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, made, 1, "a follow that was not dispatched was not kept as an Error")
	assert.Equal(t, errors.Err, made[0].Severity())
	assert.Contains(t, made[0].Title(), "deploy.yml")
	assert.Contains(t, made[0].Title(), "github.com/sbvh-nl/q.sbvh.nl")
	assert.True(t, strings.Contains(made[0].Title()+made[0].Why(), "abc123"), "the push it was for is not said")
	assert.NotEmpty(t, made[0].Why(), "what GitHub said is not kept")
}
