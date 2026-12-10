package server

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// "lease based node presence ?"
// 「[Opus 5.5] A node is present by the did it said in /nodes/, while that was read within」
// 「[Opus 5.5] presenceTTL; before any read, or after, nobody can say.」
func TestANodeIsPresentByTheDIDItSaidWhileTheReadIsFresh(t *testing.T) {
	var p presentDIDs
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

	_, known := p.known("did:key:l", now)
	assert.False(t, known, "nothing was read yet")

	p.read(map[string][]byte{
		"l": []byte(`{"did":"did:key:l","ephemeral":true}`),
		"x": []byte(`not json`),
	}, now)
	present, known := p.known("did:key:l", now.Add(presenceTTL))
	assert.True(t, known)
	assert.True(t, present)
	present, known = p.known("did:key:k", now)
	assert.True(t, known)
	assert.False(t, present, "k held no presence")

	_, known = p.known("did:key:l", now.Add(presenceTTL+time.Second))
	assert.False(t, known, "a read older than the lease says nothing")
}
