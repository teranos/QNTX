package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	grpcplugin "github.com/teranos/QNTX/plugin/grpc"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// 「[Opus 5.5] ADR-057:」
// "In a QNTX Cluster, only one Node is ever responsible for Rooms Services cluster-wide"
//
// "some things like rooms, you would say they are cluster wide, but the code seems to not agree per se."
//
// "when i close the lid of the laptop, i wont be able to get to the tg rooms anymore, the are diagonal crosshatched, and that is okay"
//
// "the resctriction on room hosting, has to do with room kind"
//
// 「[Opus 5.5] A room's kind is its provider. The node a plugin of that kind runs on answers」
// 「[Opus 5.5] for its rooms; every other node carries the caller there, as transcripts does」
// 「[Opus 5.5] for a session it does not hold (transcriptAtPeers).」

// 「[Opus 5.5] How long one peer is given to answer, and the most of its answer read back.」
const (
	roomsAskWithin = 10 * time.Second
	roomsAskBytes  = 64 << 20
)

// 「[Opus 5.5] roomsRemembered is the rooms each peer last listed, by the peer's DID: what is」
// 「[Opus 5.5] listed, away, while that peer does not answer, and where a kind is asked first.」
type roomsRemembered struct {
	mu   sync.Mutex
	last map[string][]*protocol.Room
}

func (r *roomsRemembered) keep(did string, rooms []*protocol.Room) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.last == nil {
		r.last = map[string][]*protocol.Room{}
	}
	kept := make([]*protocol.Room, 0, len(rooms))
	for _, room := range rooms {
		kept = append(kept, proto.Clone(room).(*protocol.Room))
	}
	r.last[did] = kept
}

// 「[Opus 5.5] away is the rooms of provider did last listed, of every kind when provider is」
// 「[Opus 5.5] empty, each said to be away.」
func (r *roomsRemembered) away(did, provider string) []*protocol.Room {
	r.mu.Lock()
	defer r.mu.Unlock()
	var away []*protocol.Room
	for _, room := range r.last[did] {
		if provider != "" && room.GetProvider() != provider {
			continue
		}
		held := proto.Clone(room).(*protocol.Room)
		held.Away = true
		away = append(away, held)
	}
	return away
}

// 「[Opus 5.5] holds is whether did last listed a room of provider.」
func (r *roomsRemembered) holds(did, provider string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, room := range r.last[did] {
		if room.GetProvider() == provider {
			return true
		}
	}
	return false
}

// 「[Opus 5.5] holdsRooms is whether a plugin on this node holds rooms of provider, or of any」
// 「[Opus 5.5] kind when provider is empty. A node whose plugins cannot be read is said to hold」
// 「[Opus 5.5] them, so its own refusal is what is answered.」
func (s *QNTXServer) holdsRooms(provider string) bool {
	pm, err := s.getPluginManager()
	if err != nil {
		return true
	}
	for _, p := range pm.GetAllPlugins() {
		if proxy, ok := p.(*grpcplugin.ExternalDomainProxy); ok && proxy.IsRoomsProvider() {
			if provider == "" || p.Metadata().Name == provider {
				return true
			}
		}
	}
	return false
}

// 「[Opus 5.5] roomsPeers is the peers to carry the caller to, and the caller as admitted. None」
// 「[Opus 5.5] where this node is not gated, and none for a request a peer carried here: it is」
// 「[Opus 5.5] answered by what this node holds, so two nodes do not ask each other.」
func (s *QNTXServer) roomsPeers(ctx context.Context) ([]auth.Client, auth.Admission, bool) {
	if s.authHandler == nil {
		return nil, auth.Admission{}, false
	}
	admitted, gated := auth.AdmissionFrom(ctx)
	if !gated {
		return nil, auth.Admission{}, false
	}
	// 「[Opus 5.5] A request a node carried here is the person it carries (admittedAsThePerson),」
	// 「[Opus 5.5] signed for this node as its client (carriedSignature): its ClientDID is this」
	// 「[Opus 5.5] node's own DID, whether or not the node that carried it is among its peers.」
	// "an agent is an agent"
	// "i am me"
	//
	// 「[Opus 5.5] A peer is asked as the person (askPeer carries Identity), so an agent is」
	// 「[Opus 5.5] not carried: it is answered with this node's rooms alone.」
	if admitted.Grant != nil {
		return nil, admitted, false
	}
	if admitted.ClientDID != "" {
		own, err := s.authHandler.OwnDID()
		if err != nil || admitted.ClientDID == own {
			return nil, admitted, false
		}
	}
	return s.authHandler.Peers(), admitted, true
}

// 「[Opus 5.5] away is whether peer is known to hold no presence.」
func (s *QNTXServer) away(peer auth.Client) bool {
	if s.authHandler.Present == nil {
		return false
	}
	present, known := s.authHandler.Present(peer.DID)
	return known && !present
}

// 「[Opus 5.5] roomsAtPeer is what peer answered method path with, in the first namespace of」
// 「[Opus 5.5] its that answers 200. reached is false when it answered in none of them at all.」
func (s *QNTXServer) roomsAtPeer(ctx context.Context, admitted auth.Admission, peer auth.Client, method, path string, body []byte) (answered auth.PeerAnswer, reached bool, said []string) {
	for _, namespace := range peer.Namespaces {
		var asked auth.PeerAnswer
		if method == http.MethodGet {
			asked = s.authHandler.AskPeerIn(ctx, admitted, peer, namespace, path, roomsAskWithin, roomsAskBytes)
		} else {
			asked = s.authHandler.CarryToPeerIn(ctx, admitted, peer, namespace, method, path, body, roomsAskWithin, roomsAskBytes)
		}
		if asked.Err != nil {
			said = append(said, peer.Label+"/"+namespace+": "+asked.Err.Error())
			continue
		}
		reached, answered = true, asked
		if asked.Status == http.StatusOK {
			return asked, true, nil
		}
		said = append(said, peer.Label+"/"+namespace+" answered "+strconv.Itoa(asked.Status)+": "+string(asked.Body))
	}
	return answered, reached, said
}

// 「[Opus 5.5] roomsListed is this node's rooms and every peer's. A peer that does not answer」
// 「[Opus 5.5] has its rooms listed as it last said them, away.」
func (s *QNTXServer) roomsListed(ctx context.Context, sent sigil.Sent, here *protocol.ListRoomsResponse, refused *protocol.Refusal) (any, *protocol.Refusal) {
	peers, admitted, asks := s.roomsPeers(ctx)
	if !asks || (sent["provider"] != "" && refused == nil) {
		return here, refused
	}
	if refused != nil && refused.GetWhy() != sigil.NotFound {
		return nil, refused
	}
	all := &protocol.ListRoomsResponse{}
	if here != nil {
		all.List = append(all.List, here.GetList()...)
	}
	var unasked []string
	for _, peer := range peers {
		if s.away(peer) {
			all.List = append(all.List, s.roomsAtPeers.away(peer.DID, sent["provider"])...)
			continue
		}
		answered, reached, said := s.roomsAtPeer(ctx, admitted, peer, http.MethodGet, roomsPath+roomsQuery(sent, "provider"), nil)
		if !reached {
			unasked = append(unasked, said...)
			all.List = append(all.List, s.roomsAtPeers.away(peer.DID, sent["provider"])...)
			continue
		}
		listed := &protocol.ListRoomsResponse{}
		if answered.Status != http.StatusOK {
			unasked = append(unasked, said...)
		} else if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(answered.Body, listed); err != nil {
			unasked = append(unasked, peer.Label+" answered what is no ListRoomsResponse: "+err.Error())
			continue
		}
		if sent["provider"] == "" {
			s.roomsAtPeers.keep(peer.DID, listed.GetList())
		}
		all.List = append(all.List, listed.GetList()...)
	}
	if len(all.GetList()) == 0 && refused != nil {
		if len(peers) == 0 {
			return nil, &protocol.Refusal{Why: sigil.NotFound, Says: refused.GetSays() + ", and this node has no peers to ask"}
		}
		return nil, &protocol.Refusal{Why: sigil.NotFound, Says: refused.GetSays() + ", and no peer answered with rooms: " + strings.Join(unasked, "; ")}
	}
	return all, nil
}

// 「[Opus 5.5] roomsElsewhere answers one room's call from the node that holds its kind, into」
// 「[Opus 5.5] answer, when this node does not. asked is false when this node holds it: then」
// 「[Opus 5.5] nothing was asked. The peer that last listed the kind is asked first.」
func (s *QNTXServer) roomsElsewhere(ctx context.Context, sent sigil.Sent, method, path string, answer proto.Message) (proto.Message, *protocol.Refusal, bool) {
	provider := sent["provider"]
	if s.holdsRooms(provider) {
		return nil, nil, false
	}
	peers, admitted, asks := s.roomsPeers(ctx)
	if !asks {
		return nil, nil, false
	}
	kind := provider
	if kind == "" {
		kind = "any kind"
	}
	none := "no plugin holds rooms of " + kind + " on this node"
	var holder, others []auth.Client
	for _, peer := range peers {
		if provider != "" && s.roomsAtPeers.holds(peer.DID, provider) {
			holder = append(holder, peer)
		} else {
			others = append(others, peer)
		}
	}
	var body []byte
	if method != http.MethodGet {
		var err error
		if body, err = json.Marshal(sent); err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: "what was sent did not go to JSON: " + err.Error()}, true
		}
	}
	var unasked []string
	for _, peer := range append(holder, others...) {
		if s.away(peer) {
			unasked = append(unasked, peer.Label+" is away")
			continue
		}
		answered, reached, said := s.roomsAtPeer(ctx, admitted, peer, method, path, body)
		unasked = append(unasked, said...)
		if !reached {
			continue
		}
		if answered.Status != http.StatusOK {
			// 「[Opus 5.5] The node that holds the kind refused: its refusal is the answer.」
			if provider != "" && answered.Status != http.StatusNotFound {
				return nil, &protocol.Refusal{Why: whyOfStatus(answered.Status), Says: peer.Label + ": " + string(answered.Body)}, true
			}
			continue
		}
		if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(answered.Body, answer); err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: peer.Label + " answered what is no " + string(answer.ProtoReflect().Descriptor().Name()) + ": " + err.Error()}, true
		}
		return answer, nil, true
	}
	if len(peers) == 0 {
		return nil, &protocol.Refusal{Why: sigil.NotFound, Says: none + ", and this node has no peers to ask"}, true
	}
	return nil, &protocol.Refusal{Why: sigil.NotFound, Says: none + ", and no peer answered for them: " + strings.Join(unasked, "; ")}, true
}

// 「[Opus 5.5] whyOfStatus is the refusal a peer's status says.」
func whyOfStatus(status int) string {
	switch status {
	case http.StatusBadRequest:
		return sigil.Invalid
	case http.StatusForbidden, http.StatusUnauthorized:
		return sigil.NotAllowed
	case http.StatusNotFound:
		return sigil.NotFound
	}
	return sigil.Failed
}

// 「[Opus 5.5] roomsQuery is the sent params named, as a peer's route reads them.」
func roomsQuery(sent sigil.Sent, names ...string) string {
	query := url.Values{}
	for _, name := range names {
		if sent[name] != "" {
			query.Set(name, sent[name])
		}
	}
	if len(query) == 0 {
		return ""
	}
	return "?" + query.Encode()
}

// 「[Opus 5.5] roomPath is one room's path, with rest after it.」
func roomPath(sent sigil.Sent, rest string) string {
	// 「[Opus 5.5] A room named . or .. is escaped whole: as itself, the peer's mux cleans it」
	// 「[Opus 5.5] out of the path and answers the list.」
	room := url.PathEscape(sent["room"])
	if room == "." || room == ".." {
		room = strings.ReplaceAll(room, ".", "%2E")
	}
	return roomsPath + "/" + room + rest
}
