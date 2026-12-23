package server

import (
	"context"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	grpcplugin "github.com/teranos/QNTX/plugin/grpc"
	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
)

// "the point of rooms is to implement the switch.ai way of doing rooms and to win a hackathon"
// "rooms will be plugin provided"
// "is the most elegant way of exposing Room, perhaps via the MCP say ?"
// "so my ChatGPT can also reach into a Room if wanted"

// roomsPath is where the node answers for the rooms its plugins hold (ADR-057).
const roomsPath = "/api/rooms"

func (s *QNTXServer) roomsSignum() sigil.Signum {
	provider := &protocol.Param{Name: "provider", Says: governance.Say("rooms-provider")}
	room := &protocol.Param{Name: "room", Required: true, Says: governance.Say("rooms-room")}
	thread := &protocol.Param{Name: "thread", Says: governance.Say("rooms-thread")}
	return sigil.Signum{
		Signum: &protocol.Signum{
			Name:        "rooms",
			Description: governance.Say("rooms"),
			Tags:        []string{"rooms", "agents"},
			Oasf:        []string{"ai_ml_engineering/agent_orchestration/multi_agent_coordination"},
			Sigils: []*protocol.Sigil{
				{
					Name:   "list",
					Does:   governance.Say("rooms-list"),
					Takes:  []*protocol.Param{provider},
					Answer: "protocol.ListRoomsResponse",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: roomsPath},
				},
				{
					Name:   "get",
					Does:   governance.Say("rooms-get"),
					Takes:  []*protocol.Param{room, provider},
					Answer: "protocol.GetRoomResponse",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: roomsPath + "/{room}"},
				},
				{
					Name:   "read",
					Does:   governance.Say("rooms-read"),
					Takes: []*protocol.Param{room, provider,
						{Name: "limit", Kind: sigil.Count, Says: governance.Say("rooms-read-limit")},
						{Name: "since", Says: governance.Say("rooms-read-since")},
						{Name: "before", Says: governance.Say("rooms-read-before")},
					},
					Answer: "protocol.ReadRoomResponse",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: roomsPath + "/{room}/read"},
				},
				{
					Name:   "post",
					Does:   governance.Say("rooms-post"),
					Takes:  []*protocol.Param{room, provider, {Name: "body", Required: true, Says: governance.Say("rooms-post-body")}, thread},
					Answer: "protocol.PostToRoomResponse",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: roomsPath + "/{room}/post"},
				},
				{
					Name:   "wake",
					Does:   governance.Say("rooms-wake"),
					Takes:  []*protocol.Param{room, provider, {Name: "agents", Required: true, Says: governance.Say("rooms-wake-agents")}, {Name: "says", Says: governance.Say("rooms-wake-says")}, thread},
					Answer: "protocol.WakeInRoomResponse",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: roomsPath + "/{room}/wake"},
				},
			},
		},
		Answers: map[string]sigil.Answer{
			"list": s.offeringRooms(s.roomsList), "get": s.offeringRooms(s.roomsGet), "read": s.offeringRooms(s.roomsRead),
			"post": s.offeringRooms(s.roomsPost), "wake": s.offeringRooms(s.roomsWake),
		},
	}
}

// roomsHolder is one plugin that holds rooms.
type roomsHolder struct {
	name  string
	rooms protocol.RoomsServiceClient
}

// roomsHolders is every plugin that holds rooms, by name.
func (s *QNTXServer) roomsHolders() ([]roomsHolder, *protocol.Refusal) {
	pm, err := s.getPluginManager()
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("no-plugin-holds-rooms-on-this-node", "error", err.Error())}
	}
	var holders []roomsHolder
	for _, p := range pm.GetAllPlugins() {
		proxy, ok := p.(*grpcplugin.ExternalDomainProxy)
		if !ok || !proxy.IsRoomsProvider() {
			continue
		}
		holders = append(holders, roomsHolder{name: p.Metadata().Name, rooms: proxy.RoomsServiceClient()})
	}
	slices.SortFunc(holders, func(a, b roomsHolder) int { return strings.Compare(a.name, b.name) })
	if len(holders) == 0 {
		return nil, &protocol.Refusal{Why: sigil.NotFound, Says: governance.Say("no-plugin-holds-rooms-on-this-node-2")}
	}
	return holders, nil
}

// roomsOf is the plugin that holds rooms under name, or the one plugin that
// holds rooms when name is empty.
func (s *QNTXServer) roomsOf(name string) (string, protocol.RoomsServiceClient, *protocol.Refusal) {
	held, refused := s.roomsHolders()
	if refused != nil {
		return "", nil, refused
	}
	var holders []string
	clients := map[string]protocol.RoomsServiceClient{}
	for _, holder := range held {
		holders = append(holders, holder.name)
		clients[holder.name] = holder.rooms
	}
	if name == "" {
		if len(holders) > 1 {
			return "", nil, &protocol.Refusal{Why: sigil.Invalid, Param: "provider", Says: governance.Say("several-plugins-hold-rooms-name-one", "holders", strings.Join(holders, ", "))}
		}
		name = holders[0]
	}
	client, holds := clients[name]
	if !holds {
		return "", nil, &protocol.Refusal{Why: sigil.NotFound, Param: "provider", Says: governance.Say("holds-no-rooms-does", "name", name, "holders", strings.Join(holders, ", "))}
	}
	return name, client, nil
}

// roomsBy is who asks, as a room holds them: an agent by its token, by the
// token's DID and label; a person by their identity and what they are called,
// so what they say in a room is said under their name and not the node's.
//
// "What is weird is that it's not showing my name, root"
func roomsBy(ctx context.Context) *protocol.RoomAgent {
	admitted, known := auth.AdmissionFrom(ctx)
	if !known {
		return nil
	}
	if admitted.Grant != nil {
		return &protocol.RoomAgent{Did: admitted.Grant.DID, Name: admitted.Grant.Label}
	}
	if admitted.Identity == "" {
		return nil
	}
	name := admitted.DisplayName
	if name == "" {
		name = admitted.Identity
	}
	return &protocol.RoomAgent{Did: admitted.Identity, Name: name}
}

func roomsFailed(err error) *protocol.Refusal {
	return &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
}

// roomsList answers one provider's rooms, or, none named, every provider's.
func (s *QNTXServer) roomsList(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	if sent["provider"] != "" {
		provider, rooms, refused := s.roomsOf(sent["provider"])
		if refused != nil {
			return nil, refused
		}
		answer, err := rooms.ListRooms(ctx, &protocol.ListRoomsRequest{Provider: provider, By: roomsBy(ctx)})
		if err != nil {
			return nil, roomsFailed(err)
		}
		for _, room := range answer.GetList() {
			s.roomOfNode(room)
		}
		return answer, nil
	}
	holders, refused := s.roomsHolders()
	if refused != nil {
		return nil, refused
	}
	all := &protocol.ListRoomsResponse{}
	for _, holder := range holders {
		answer, err := holder.rooms.ListRooms(ctx, &protocol.ListRoomsRequest{Provider: holder.name, By: roomsBy(ctx)})
		if err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("did-not-list-its-rooms", "name", holder.name, "error", err.Error())}
		}
		all.List = append(all.List, answer.GetList()...)
	}
	for _, room := range all.GetList() {
		s.roomOfNode(room)
	}
	return all, nil
}

func (s *QNTXServer) roomsGet(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	provider, rooms, refused := s.roomsOf(sent["provider"])
	if refused != nil {
		return nil, refused
	}
	answer, err := rooms.GetRoom(ctx, &protocol.GetRoomRequest{Provider: provider, By: roomsBy(ctx), Room: sent["room"]})
	if err != nil {
		return nil, roomsFailed(err)
	}
	s.roomOfNode(answer.GetRoom())
	// Only in the Node Room is a claude or an agy the Node Agent.
	if answer.GetRoom().GetName() == nodeRoomName {
		for _, agent := range answer.GetAgents() {
			s.roomAgentAs(agent)
		}
	}
	return answer, nil
}

func (s *QNTXServer) roomsRead(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	limit := 0
	if sent["limit"] != "" {
		var err error
		if limit, err = strconv.Atoi(sent["limit"]); err != nil || limit < 0 || limit > math.MaxInt32 {
			return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "limit", Says: governance.Say("limit-is-a-whole-number-from-0", "max-int32", strconv.Itoa(math.MaxInt32), "sent", sent["limit"])}
		}
	}
	provider, rooms, refused := s.roomsOf(sent["provider"])
	if refused != nil {
		return nil, refused
	}
	answer, err := rooms.ReadRoom(ctx, &protocol.ReadRoomRequest{Provider: provider, By: roomsBy(ctx), Room: sent["room"], Limit: int32(limit), Since: sent["since"], Before: sent["before"]})
	if err != nil {
		return nil, roomsFailed(err)
	}
	return answer, nil
}

func (s *QNTXServer) roomsPost(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	if refused := throughLaye(ctx, governance.Say("posting-in-a-room")); refused != nil {
		return nil, refused
	}
	provider, rooms, refused := s.roomsOf(sent["provider"])
	if refused != nil {
		return nil, refused
	}
	answer, err := rooms.PostToRoom(ctx, &protocol.PostToRoomRequest{Provider: provider, By: roomsBy(ctx), Room: sent["room"], Body: sent["body"], Thread: sent["thread"]})
	if err != nil {
		return nil, roomsFailed(err)
	}
	return answer, nil
}

func (s *QNTXServer) roomsWake(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	if refused := throughLaye(ctx, governance.Say("waking-agents-in-a-room")); refused != nil {
		return nil, refused
	}
	provider, rooms, refused := s.roomsOf(sent["provider"])
	if refused != nil {
		return nil, refused
	}
	var agents []*protocol.RoomAgent
	for _, name := range strings.Split(sent["agents"], ",") {
		if name = strings.TrimSpace(name); name != "" {
			agents = append(agents, &protocol.RoomAgent{Name: name})
		}
	}
	if len(agents) == 0 {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "agents", Says: governance.Say("name-at-least-one-agent-to-wake")}
	}
	answer, err := rooms.WakeInRoom(ctx, &protocol.WakeInRoomRequest{Provider: provider, By: roomsBy(ctx), Room: sent["room"], Agents: agents, Says: sent["says"], Thread: sent["thread"]})
	if err != nil {
		return nil, roomsFailed(err)
	}
	// A woken Node Agent is woken on the node: its turn runs, and its answer
	// is posted into the room.
	s.wakeNodeAgents(ctx, provider, rooms, sent["room"], sent["thread"], sent["says"], answer)
	for _, woken := range answer.GetWoken() {
		if woken.GetReach() == protocol.RoomReach_ROOM_REACH_ARRIVES {
			s.roomAgentAs(woken.GetAgent())
		}
	}
	return answer, nil
}
