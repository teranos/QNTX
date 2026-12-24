package server

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"

	answering "github.com/teranos/QNTX/internal/answered"
	"github.com/teranos/QNTX/server/comet"
)

// "and Comet not working is pretty serious if you ask me."
// "like, the issue will not go away"
//
// 「[Fable 5.2] On q, 2026-12-23, grove's comet did not build from ground 3b903a5, 213f234 and 21b5b54, and the」
// 「[Fable 5.2] node kept no Error of it: each sky on l raised what it was told, under a new title for each ground.」
// 「[Fable 5.2] The node keeps it as its own, one Error for the comet whichever ground it was built from.」
func TestACometThatDidNotBuildIsKeptAsThisNodesErrorWhicheverGround(t *testing.T) {
	var mu sync.Mutex
	var made []errors.Error
	answering.KeepWith(func(e errors.Error, _ string) { mu.Lock(); made = append(made, e); mu.Unlock() })
	t.Cleanup(func() { answering.KeepWith(nil) })

	n, err := comet.Of("/comet/sbvh-nl/grove/aarch64-darwin/11891969590756380497")
	require.NoError(t, err)
	said := errors.New("source/lexer.d(4): Error: unable to read module `read`")
	cometFailed(zap.NewNop().Sugar(), n, "213f234", said)
	cometFailed(zap.NewNop().Sugar(), n, "21b5b54", said)

	require.Len(t, made, 2)
	assert.Equal(t, "the comet of sbvh-nl/grove/aarch64-darwin did not build", made[0].Title())
	assert.Equal(t, made[0].Title(), made[1].Title(), "the same Error from the next ground")
	assert.Equal(t, "from ground 21b5b54: source/lexer.d(4): Error: unable to read module `read`", made[1].Why())
	assert.Equal(t, "comet", made[0].Context().Surface)
}
