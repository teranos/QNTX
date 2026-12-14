package server

import (
	"context"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	grpcplugin "github.com/teranos/QNTX/plugin/grpc"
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
	provider := &protocol.Param{Name: "provider", Says: "The plugin that holds the room, by its name. Not sent, the one plugin that holds rooms."}
	room := &protocol.Param{Name: "room", Required: true, Says: "The room, as its provider names it."}
	thread := &protocol.Param{Name: "thread", Says: "The thread inside the room to answer in. Empty is the room itself."}
	return sigil.Signum{
		Signum: &protocol.Signum{
			Name:        "rooms",
			Description: "The rooms the node's plugins hold (ADR-057): what is said in each, and who is woken there.",
			Tags:        []string{"rooms", "agents"},
			Oasf:        []string{"ai_ml_engineering/agent_orchestration/multi_agent_coordination"},
			Sigils: []*protocol.Sigil{
				{
					Name:   "list",
					Does:   "Every room a plugin holds.",
					Takes:  []*protocol.Param{provider},
					Answer: "protocol.ListRoomsResponse",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: roomsPath},
				},
				// "+"
				// "and then i see my own telegram groups, and i pick one of them to see as a room going forwards"
				{
					Name: "create",
					Does: "Makes a room of the provider named: a Telegram group picked to be a room, say.",
					Takes: []*protocol.Param{provider,
						{Name: "name", Says: "What the room is called."},
						{Name: "description", Says: "What the room is for."},
						{Name: "connected", Says: "What the room is connected to, as its provider names it: a Telegram group's id, say."},
					},
					Answer: "protocol.CreateRoomResponse",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: roomsPath},
				},
				{
					Name:   "get",
					Does:   "One room: what it is, what it is connected to, and the agents in it.",
					Takes:  []*protocol.Param{room, provider},
					Answer: "protocol.GetRoomResponse",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: roomsPath + "/{room}"},
				},
				{
					Name:   "read",
					Does:   "What was said in a room, oldest first.",
					Takes: []*protocol.Param{room, provider,
						{Name: "limit", Kind: sigil.Count, Says: "The most to answer."},
						{Name: "since", Says: "Only what was said at or after this, RFC3339."},
						{Name: "before", Says: "Only what was said before this, RFC3339."},
					},
					Answer: "protocol.ReadRoomResponse",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: roomsPath + "/{room}/read"},
				},
				{
					Name:   "post",
					Does:   "Says something in a room, as whoever asks: an agent by its token, a person as no agent.",
					Takes:  []*protocol.Param{room, provider, {Name: "body", Required: true, Says: "What is said."}, thread},
					Answer: "protocol.PostToRoomResponse",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: roomsPath + "/{room}/post"},
				},
				{
					Name:   "wake",
					Does:   "Wakes agents in a room with what is said to them, and answers whether each wake arrives. A woken Node Agent runs a turn on the node, and its answer is posted into the room as it.",
					Takes:  []*protocol.Param{room, provider, {Name: "agents", Required: true, Says: "The agents to wake, by the names the room holds them under, comma-separated."}, {Name: "says", Says: "What they are woken with."}, thread},
					Answer: "protocol.WakeInRoomResponse",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: roomsPath + "/{room}/wake"},
				},
			},
		},
		Answers: map[string]sigil.Answer{
			"list": s.offeringRooms(s.roomsList), "create": s.offeringRooms(s.roomsCreate), "get": s.offeringRooms(s.roomsGet), "read": s.offeringRooms(s.roomsRead),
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
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: "no plugin holds rooms on this node: " + err.Error()}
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
		return nil, &protocol.Refusal{Why: sigil.NotFound, Says: "no plugin holds rooms on this node: a plugin holds them by declaring rooms_provider"}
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
			return "", nil, &protocol.Refusal{Why: sigil.Invalid, Param: "provider", Says: "several plugins hold rooms: " + strings.Join(holders, ", ") + "; name one"}
		}
		name = holders[0]
	}
	client, holds := clients[name]
	if !holds {
		return "", nil, &protocol.Refusal{Why: sigil.NotFound, Param: "provider", Says: name + " holds no rooms; " + strings.Join(holders, ", ") + " does"}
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
	here, refused := s.roomsListHere(ctx, sent)
	return s.roomsListed(ctx, sent, here, refused)
}

// 「[Opus 5.5] roomsListHere is the rooms this node's own plugins hold.」
func (s *QNTXServer) roomsListHere(ctx context.Context, sent sigil.Sent) (*protocol.ListRoomsResponse, *protocol.Refusal) {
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
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: holder.name + " did not list its rooms: " + err.Error()}
		}
		all.List = append(all.List, answer.GetList()...)
	}
	for _, room := range all.GetList() {
		s.roomOfNode(room)
	}
	return all, nil
}

func (s *QNTXServer) roomsGet(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	if answer, refused, asked := s.roomsElsewhere(ctx, sent, http.MethodGet, roomPath(sent, roomsQuery(sent, "provider")), &protocol.GetRoomResponse{}); asked {
		return answer, refused
	}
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
			return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "limit", Says: "limit is a whole number from 0 to " + strconv.Itoa(math.MaxInt32) + ", and " + sent["limit"] + " is not"}
		}
	}
	if answer, refused, asked := s.roomsElsewhere(ctx, sent, http.MethodGet, roomPath(sent, "/read"+roomsQuery(sent, "provider", "limit", "since", "before")), &protocol.ReadRoomResponse{}); asked {
		return answer, refused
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
	if refused := throughLaye(ctx, "posting in a room"); refused != nil {
		return nil, refused
	}
	if answer, refused, asked := s.roomsElsewhere(ctx, sent, http.MethodPost, roomPath(sent, "/post"), &protocol.PostToRoomResponse{}); asked {
		return answer, refused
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
	if refused := throughLaye(ctx, "waking agents in a room"); refused != nil {
		return nil, refused
	}
	if answer, refused, asked := s.roomsElsewhere(ctx, sent, http.MethodPost, roomPath(sent, "/wake"), &protocol.WakeInRoomResponse{}); asked {
		return answer, refused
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
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "agents", Says: "name at least one agent to wake"}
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

func (s *QNTXServer) roomsCreate(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	if refused := throughLaye(ctx, "making a room"); refused != nil {
		return nil, refused
	}
	if answer, refused, asked := s.roomsElsewhere(ctx, sent, http.MethodPost, roomsPath, &protocol.CreateRoomResponse{}); asked {
		return answer, refused
	}
	provider, rooms, refused := s.roomsOf(sent["provider"])
	if refused != nil {
		return nil, refused
	}
	answer, err := rooms.CreateRoom(ctx, &protocol.CreateRoomRequest{Provider: provider, By: roomsBy(ctx), Name: sent["name"], Description: sent["description"], Connected: sent["connected"]})
	if err != nil {
		return nil, roomsFailed(err)
	}
	s.roomOfNode(answer.GetCreated())
	return answer, nil
}
