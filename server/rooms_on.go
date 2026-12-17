package server

import (
	"context"
	"net/http"
	"strconv"
	"sync"

	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/sigil"
)

// "I kind of just want to shed the room for a bit, until i find it usefull again."
//
// "i want to cut scope a bit for this project and i think saying, we wont do rooms properly before V1 is fine"
//
// "you dont need to tear out code per se, it just needs to not be something i interact with anymore in the web ui, and its backend piece can be shut down"
//
// "like, if i want to use a bigger box in the future, i could do so, and enable rooms again"
//
// 「[Opus 5.5] Rooms (ADR-057) are off until ROOT switches them on, in the am element. Off,」
// 「[Opus 5.5] the node offers no rooms: the rooms signum is in no document, no tool and no」
// 「[Opus 5.5] i reaches, and its paths refuse. Nothing is said into or out of the Node」
// 「[Opus 5.5] Room, and no PR comment is kept for it.」

// 「[Opus 5.5] A ROOMS line says whether the node offers rooms; the newest holds.」
const (
	roomsSubject = "ROOMS"
	roomsOnLine  = "on"
)

// 「[Opus 5.5] roomsSwitch is whether rooms are on, held once the ROOMS line was read,」
// 「[Opus 5.5] since what is offered asks it on every request.」
type roomsSwitch struct {
	mu    sync.Mutex
	known bool
	on    bool
}

// 「[Opus 5.5] roomsOn is whether the node offers rooms. Until the ROOMS line reads, as」
// 「[Opus 5.5] before the node holds its store, they are off and the line is read again at」
// 「[Opus 5.5] the next asking; am rooms says why it did not read.」
func (s *QNTXServer) roomsOn() bool {
	s.rooms.mu.Lock()
	defer s.rooms.mu.Unlock()
	if s.rooms.known {
		return s.rooms.on
	}
	on, err := s.nodeRecords().Rooms()
	if err != nil {
		return false
	}
	s.rooms.known, s.rooms.on = true, on
	return on
}

// 「[Opus 5.5] Rooms is whether ROOT switched rooms on. Never switched, they are off.」
func (r NodeRecords) Rooms() (bool, error) {
	newest, err := r.newest(roomsSubject)
	if err != nil {
		return false, err
	}
	as, ok := newest[roomsOnLine]
	if !ok {
		return false, nil
	}
	on, _ := as.Attributes["enabled"].(bool)
	return on, nil
}

// 「[Opus 5.5] SetRooms writes whether rooms are on.」
func (r NodeRecords) SetRooms(actor string, on bool) error {
	return r.nodeRecord(actor, roomsSubject, roomsOnLine, "_", map[string]any{"enabled": on})
}

// 「[Opus 5.5] roomsOff is what a rooms path answers while rooms are off.」
var roomsOff = &protocol.Refusal{Why: sigil.NotFound, Says: "rooms are off on this node; ROOT switches them on in the am element"}

// 「[Opus 5.5] roomsWithheld is the rooms paths while rooms are off. The mux still holds」
// 「[Opus 5.5] them (answeredFromSigils), and a path no sigil offers is ROOT's alone, so」
// 「[Opus 5.5] without this ROOT would be told it reaches rooms that refuse it.」
func (s *QNTXServer) roomsWithheld() map[string]bool {
	if s.roomsOn() {
		return nil
	}
	withheld := map[string]bool{}
	for _, held := range s.roomsSignum().GetSigils() {
		withheld[held.GetHttp().GetPath()] = true
	}
	return withheld
}

// 「[Opus 5.5] offeringRooms is answer, or roomsOff while rooms are off.」
func (s *QNTXServer) offeringRooms(answer sigil.Answer) sigil.Answer {
	return func(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
		if !s.roomsOn() {
			return nil, roomsOff
		}
		return answer(ctx, sent)
	}
}

// 「[Opus 5.5] amRooms is what am rooms answers: whether rooms are on.」
type amRooms struct {
	Enabled bool `json:"enabled"`
}

const amRoomsPath = "/am/rooms"

func amRoomsSigils() []*protocol.Sigil {
	gives := []*protocol.Field{{Name: "enabled", Says: "Whether the node offers rooms (ADR-057)."}}
	return []*protocol.Sigil{
		{
			Name:  "rooms",
			Does:  "Whether the node offers rooms (ADR-057). Off until ROOT switches them on.",
			Gives: gives,
			Http:  &protocol.Endpoint{Method: http.MethodGet, Path: amRoomsPath},
		},
		{
			Name:  "rooms_set",
			Does:  "Switch rooms on or off for the node. Off, the node offers no rooms and says nothing into or out of them.",
			Takes: []*protocol.Param{{Name: "enabled", Required: true, Says: "true or false."}},
			Gives: gives,
			Http:  &protocol.Endpoint{Method: http.MethodPost, Path: amRoomsPath},
		},
	}
}

func (s *QNTXServer) amRooms(context.Context, sigil.Sent) (any, *protocol.Refusal) {
	on, err := s.nodeRecords().Rooms()
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: "whether rooms are on was not read: " + err.Error()}
	}
	return amRooms{Enabled: on}, nil
}

func (s *QNTXServer) amRoomsSet(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	on, err := strconv.ParseBool(sent["enabled"])
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "enabled", Says: "enabled is true or false, and this said " + sent["enabled"]}
	}
	s.rooms.mu.Lock()
	defer s.rooms.mu.Unlock()
	if err := s.nodeRecords().SetRooms(actorOf(ctx), on); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	s.rooms.known, s.rooms.on = true, on
	if s.logger != nil {
		s.logger.Infow("Rooms switched", "on", on, "by", actorOf(ctx))
	}
	return amRooms{Enabled: on}, nil
}
