package server

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/internal/nodedid"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/sigil"
)

// 「[Opus 5.5] The signum says what it holds, so it is served. On t, 2026-12-13 17:50, the」
// 「[Opus 5.5] node stopped 25 times because the sigil create gave created and said nothing of it.」
func TestTheRoomsSignumIsServed(t *testing.T) {
	signum, err := answeredOf(bareNode().roomsSignum())
	require.NoError(t, err)
	require.NoError(t, signum.Check())
}

// A read past what a provider's int32 holds is refused, not sent on negative.
func TestARoomReadPastInt32IsRefused(t *testing.T) {
	s := servedForTest(t)
	_, refused := s.roomsRead(t.Context(), sigil.Sent{"room": "node", "limit": "2147483648"})
	require.NotNil(t, refused)
	assert.Equal(t, sigil.Invalid, refused.GetWhy())
	assert.Equal(t, "limit", refused.GetParam())
}

// 「[Opus 5.5] With rooms on and no plugin holding them, every room sigil says so.」
func TestNoPluginHoldingRoomsIsSaid(t *testing.T) {
	s := servedForTest(t)
	s.rooms.hold(true)
	for name, answer := range s.roomsSignum().Answers {
		// 「[Opus 5.5] A person in their own session: an agent is refused before any plugin is asked.」
		_, refused := answer(asAPerson(), sigil.Sent{"room": "node", "body": "hi", "agents": "lamplighter"})
		require.NotNil(t, refused, name)
		assert.Contains(t, refused.GetSays(), "no plugin holds rooms on this node", name)
	}
}

// "i want all Node Agents to be in the Node Room"
func TestTheNodeRoomIsOfThisNode(t *testing.T) {
	s := &QNTXServer{nodeDID: &nodedid.Handler{DID: "did:key:z6Mknode"}}
	node, other := &protocol.Room{Name: nodeRoomName}, &protocol.Room{Name: "pond"}
	s.roomOfNode(node)
	s.roomOfNode(other)
	assert.Equal(t, "did:key:z6Mknode", node.GetOf().GetNode())
	assert.Nil(t, other.GetOf())
}

// A woken Node Agent's answer is what its turn said, whichever harness ran it.
func TestAWokenNodeAgentAnswersInItsHarnessWords(t *testing.T) {
	assert.Equal(t, "here", saidText(&protocol.NodeAgentSaid{Claude: &protocol.ClaudeSaid{Answer: "here"}}))
	assert.Equal(t, "too", saidText(&protocol.NodeAgentSaid{Pi: &protocol.PiSaid{Answer: "too"}}))
	assert.Equal(t, "", saidText(&protocol.NodeAgentSaid{}))
}

// A room's agent that is no Node Agent is left as the provider holds it.
func TestARoomAgentTheNodeDoesNotRunIsLeftAlone(t *testing.T) {
	s := &QNTXServer{}
	agent := &protocol.RoomAgent{Name: "claude", Harness: "switch"}
	s.roomAgentAs(agent)
	assert.Equal(t, "switch", agent.GetHarness())
	assert.Empty(t, agent.GetModel())
}

// A room's agent held under another DID is not the Node Agent, whatever its name.
func TestANamesakeUnderAnotherDIDIsNotTheNodeAgent(t *testing.T) {
	s := &QNTXServer{nodeAgent: &rootAgent{did: "did:key:z6Mkagent"}}
	agent := &protocol.RoomAgent{Name: "claude", Did: "did:key:z6Mkother", Harness: "switch"}
	s.roomAgentAs(agent)
	assert.Equal(t, "switch", agent.GetHarness())
	assert.Equal(t, "did:key:z6Mkother", agent.GetDid())
}

// A file a woken Node Agent writes for the room is sent with its answer.
func TestAWokenNodeAgentsFileGoesIntoTheRoom(t *testing.T) {
	s := servedForTest(t)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plot.png"), []byte("\x89PNG"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "nested"), 0o700))
	files := s.answerFiles(dir)
	require.Len(t, files, 1)
	assert.Equal(t, "plot.png", files[0].GetName())
	assert.Equal(t, "image/png", files[0].GetType())
	assert.Equal(t, []byte("\x89PNG"), files[0].GetData())
}

// A file too large for the room, a link out of the directory, and files past
// the most a room takes are not sent.
func TestAWokenNodeAgentsFilesAreBounded(t *testing.T) {
	s := servedForTest(t)
	dir, outside := t.TempDir(), t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "huge.bin"), make([]byte, roomFilesMost+1), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(outside, "secret"), []byte("no"), 0o600))
	require.NoError(t, os.Symlink(filepath.Join(outside, "secret"), filepath.Join(dir, "link")))
	for i := range roomFilesMany + 2 {
		require.NoError(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("z%02d.txt", i)), nil, 0o600))
	}
	files := s.answerFiles(dir)
	require.Len(t, files, roomFilesMany)
	for _, file := range files {
		assert.NotEqual(t, "huge.bin", file.GetName())
		assert.NotEqual(t, "link", file.GetName())
	}
}
