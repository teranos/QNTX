package server

import (
	"context"
	"net/http"
	"testing"

	"github.com/teranos/QNTX/internal/roomcomments"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/reach"
	"github.com/teranos/QNTX/server/sigil"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 「[Opus 5.5] roomsOffered is whether the node offers the rooms signum, and whether ROOT」
// 「[Opus 5.5] is told it reaches /api/rooms, which is what the web's Rooms needs.」
func roomsOffered(t *testing.T, s *QNTXServer) (signum, reached bool) {
	t.Helper()
	for _, served := range s.checkedSigna() {
		if served.GetName() == "rooms" {
			signum = true
		}
	}
	root := auth.WithAdmission(context.Background(), auth.Admitted(auth.LevelRoot, "garden"))
	answered, refusal := s.iReaches(root, sigil.Sent{"paths": roomsPath})
	require.Nil(t, refusal)
	return signum, len(answered.(*protocol.Reaches).GetPaths()) == 1
}

// "I kind of just want to shed the room for a bit, until i find it usefull again."
// "like, if i want to use a bigger box in the future, i could do so, and enable rooms again"
func TestRoomsAreOffUntilROOTSwitchesThemOnInAm(t *testing.T) {
	s := rootKnowingServer(t)
	s.answering = map[string]reach.Answering{}
	for _, path := range reach.Paths() {
		s.answer(path, func(http.ResponseWriter, *http.Request) {})
	}
	served, _, err := reach.Open(s.answering, s.wrapping(), s.runtime())
	require.NoError(t, err)
	s.served = served
	root := auth.WithAdmission(context.Background(), auth.Admitted(auth.LevelRoot, "garden"))

	// 「[Opus 5.5] Never switched: off. Nothing offers them, and ROOT is not told it reaches them.」
	assert.False(t, s.roomsOn())
	signum, reached := roomsOffered(t, s)
	assert.False(t, signum, "the rooms signum is offered while rooms are off")
	assert.False(t, reached, "ROOT is told it reaches %s while rooms are off", roomsPath)

	// 「[Opus 5.5] The mux still holds the paths, and each refuses.」
	_, mounted := s.answeredFromSigils()[roomsPath]
	assert.True(t, mounted, "%s is not mounted, so switching rooms on would need a restart", roomsPath)
	var rooms sigil.Signum
	for _, declared := range s.signaWith(true) {
		if declared.GetName() == "rooms" {
			rooms = declared
		}
	}
	for name, answer := range rooms.Answers {
		_, refusal := answer(root, sigil.Sent{"room": "node"})
		assert.Equal(t, roomsOff, refusal, "rooms %s answered while rooms are off", name)
	}

	// 「[Opus 5.5] Nothing is kept for the Node Room while it is off.」
	s.nodeDB = nil
	assert.NoError(t, s.keepRoomComment(context.Background(), &roomcomments.Comment{URL: "https://github.com/o/r/pull/1#issuecomment-1"}))

	// 「[Opus 5.5] ROOT switches them on in am: offered, reached, and read back from the line.」
	said, refusal := s.amRoomsSet(root, sigil.Sent{"enabled": "true"})
	require.Nil(t, refusal)
	assert.Equal(t, amRooms{Enabled: true}, said)
	signum, reached = roomsOffered(t, s)
	assert.True(t, signum, "the rooms signum is not offered once ROOT switched rooms on")
	assert.True(t, reached, "ROOT is not told it reaches %s once rooms are on", roomsPath)
	s.rooms.forget()
	assert.True(t, s.roomsOn(), "the ROOMS line ROOT wrote does not read back as on")

	// 「[Opus 5.5] And off again.」
	_, refusal = s.amRoomsSet(root, sigil.Sent{"enabled": "false"})
	require.Nil(t, refusal)
	signum, reached = roomsOffered(t, s)
	assert.False(t, signum)
	assert.False(t, reached)
	s.rooms.forget()
	assert.False(t, s.roomsOn())
}

// 「[Opus 5.5] forget is the switch as a node that just began holds it: the line not yet read.」
func (r *roomsSwitch) forget() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.known = false
}

// 「[Opus 5.5] hold is the switch as the ROOMS line says on, or off.」
func (r *roomsSwitch) hold(on bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.known, r.on = true, on
}
