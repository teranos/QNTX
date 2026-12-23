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

// "A new machine should not need this by hand."
//
// 「[Fable 5.2] A key that gave no name is handed to laye by the node it is present as, so it is」
// 「[Fable 5.2] put before the node's ROOT. One that gave a name keeps it, and a key that is no」
// 「[Fable 5.2] node's is still handed with none.」
func TestAKeyThatGaveNoNameIsCalledByTheNodeItIsPresentAs(t *testing.T) {
	var p presentDIDs
	now := time.Date(2026, 12, 23, 11, 26, 41, 0, time.UTC)

	assert.Equal(t, "", p.calledUnknown("did:key:t", "", now), "nothing was read yet")

	p.read(map[string][]byte{
		"T": []byte(`{"did":"did:key:t","origin":"http://t.localhost:8770"}`),
	}, now)
	assert.Equal(t, "node T", p.calledUnknown("did:key:t", "", now))
	assert.Equal(t, "its own name", p.calledUnknown("did:key:t", "its own name", now))
	assert.Equal(t, "", p.calledUnknown("did:key:a-session", "", now), "no node is present by this key")
	assert.Equal(t, "", p.calledUnknown("did:key:t", "", now.Add(presenceTTL+time.Second)), "a read older than the lease says nothing")
}
