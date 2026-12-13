package server

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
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
// 「[Opus 5.5] A node no plugin holds rooms on asks its peers, as the caller, as transcripts」
// 「[Opus 5.5] does for a session it does not hold (transcriptAtPeers). Only what reads a room」
// 「[Opus 5.5] is asked there: list, get and read.」

// 「[Opus 5.5] How long one peer is given to answer, and the most of its answer read back.」
const (
	roomsAskWithin = 10 * time.Second
	roomsAskBytes  = 64 << 20
)

// 「[Opus 5.5] holdsRooms is whether a plugin on this node holds rooms. A node whose plugins」
// 「[Opus 5.5] cannot be read is said to hold them, so its own refusal is what is answered.」
func (s *QNTXServer) holdsRooms() bool {
	pm, err := s.getPluginManager()
	if err != nil {
		return true
	}
	for _, p := range pm.GetAllPlugins() {
		if proxy, ok := p.(*grpcplugin.ExternalDomainProxy); ok && proxy.IsRoomsProvider() {
			return true
		}
	}
	return false
}

// 「[Opus 5.5] roomsElsewhere answers path from the peer that holds rooms, into answer, when」
// 「[Opus 5.5] no plugin here does. asked is false when this node holds rooms itself: then」
// 「[Opus 5.5] nothing was asked. A request a peer carried here is not carried on, so two」
// 「[Opus 5.5] nodes without rooms do not ask each other.」
func (s *QNTXServer) roomsElsewhere(ctx context.Context, path string, answer proto.Message) (proto.Message, *protocol.Refusal, bool) {
	if s.holdsRooms() {
		return nil, nil, false
	}
	none := &protocol.Refusal{Why: sigil.NotFound, Says: "no plugin holds rooms on this node: a plugin holds them by declaring rooms_provider"}
	if s.authHandler == nil {
		return nil, none, true
	}
	admitted, gated := auth.AdmissionFrom(ctx)
	if !gated {
		return nil, none, true
	}
	peers := s.authHandler.Peers()
	// 「[Opus 5.5] A request a peer carried here is the person it carries (admittedAsThePerson):」
	// 「[Opus 5.5] no Grant, and the node that signed it is its TokenDID.」
	for _, peer := range peers {
		if peer.DID == admitted.TokenDID {
			return nil, &protocol.Refusal{Why: sigil.NotFound, Says: none.Says + "; asked by " + peer.Label + ", which is not asked again"}, true
		}
	}
	var unasked []string
	for _, peer := range peers {
		for _, namespace := range peer.Namespaces {
			asked := s.authHandler.AskPeerIn(ctx, admitted, peer, namespace, path, roomsAskWithin, roomsAskBytes)
			if asked.Err != nil {
				unasked = append(unasked, peer.Label+"/"+namespace+": "+asked.Err.Error())
				continue
			}
			if asked.Status != http.StatusOK {
				unasked = append(unasked, peer.Label+"/"+namespace+" answered "+strconv.Itoa(asked.Status)+": "+string(asked.Body))
				continue
			}
			if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(asked.Body, answer); err != nil {
				unasked = append(unasked, peer.Label+"/"+namespace+" answered what is no "+string(answer.ProtoReflect().Descriptor().Name())+": "+err.Error())
				continue
			}
			return answer, nil, true
		}
	}
	if len(peers) == 0 {
		return nil, &protocol.Refusal{Why: sigil.NotFound, Says: none.Says + ", and this node has no peers to ask"}, true
	}
	return nil, &protocol.Refusal{Why: sigil.NotFound, Says: none.Says + ", and no peer answered for them: " + strings.Join(unasked, "; ")}, true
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
