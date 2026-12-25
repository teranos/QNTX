package auth

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// "but i dont want nodes to matter"
//
// 「[Opus 5.6] A node signs for work before it is known who will do it, and any node that knows it takes」
// 「[Opus 5.6] that: once, for that work, and from no stranger.」
func TestANodeSignsForWorkAnyNodeThatKnowsItWillTake(t *testing.T) {
	does, _, _ := authorizingHandler(t)
	key, did := otherNode(t)
	require.NoError(t, does.DeclarePeer(peerName, did, []string{"Ground"}, elsewhereOrigin, elsewhereOrigin))
	hands := handlerWithDoors(t)
	hands.nodeKey = key

	signed, err := hands.SignWork("mail")
	require.NoError(t, err)
	_, err = does.WorkFrom("builds", signed)
	require.Error(t, err, "it was signed for mail")
	from, err := does.WorkFrom("mail", signed)
	require.NoError(t, err)
	assert.Equal(t, did, from)
	_, err = does.WorkFrom("mail", signed)
	require.Error(t, err, "a signature is spent once")

	hands.nodeKey, _ = otherNode(t)
	signed, err = hands.SignWork("mail")
	require.NoError(t, err)
	_, err = does.WorkFrom("mail", signed)
	require.Error(t, err, "a node nobody declared")
	_, err = does.WorkFrom("mail", "")
	require.Error(t, err, "nobody signed")
}
