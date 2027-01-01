package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// "but i dont want nodes to matter"
//
// 「[Opus 5.6] Memory is kept by the node that keeps the vault, which says so on its card」
// 「[Opus 5.6] (keeps.go). Whatever a node is asked about memory, it asks that one.」

// 「[Opus 5.6] How long the node that keeps memory is given, and the most of an answer read back.」
const (
	memoryAskWithin = 20 * time.Second
	memoryAskBytes  = 32 << 20
)

// 「[Opus 5.6] memoryAsk is how one memory sigil is asked of the node that keeps memory: the」
// 「[Opus 5.6] params its path names, in order, what the path ends in, and what it answers.」
type memoryAsk struct {
	takes  []string
	then   string
	posts  bool
	answer func() proto.Message
}

func memoryAnswered() proto.Message   { return &protocol.Memory{} }
func memoriesAnswered() proto.Message { return &protocol.Memories{} }

// 「[Opus 5.6] whereMemoryIs answers a memory sigil where memory is kept: here, or at the」
// 「[Opus 5.6] peer that keeps it, asked as the caller.」
func (s *QNTXServer) whereMemoryIs(here sigil.Answer, ask memoryAsk) sigil.Answer {
	return func(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
		peer, elsewhere, refused := s.memoryKeeper(ctx)
		if refused != nil {
			return nil, refused
		}
		if !elsewhere {
			return here(ctx, sent)
		}
		path := memoryPath
		for _, param := range ask.takes {
			name := sent[param]
			if !aNoteName(name) {
				// 「[Opus 5.6] Refused in the words it is refused in where memory is kept.」
				says := "a-memory-store-is-named-as-one"
				if param == "memory" {
					says = "a-memory-is-named-as-one-note"
				}
				return nil, &protocol.Refusal{Why: sigil.Invalid, Param: param, Says: governance.Say(says, "name", name)}
			}
			path += "/" + url.PathEscape(name)
		}
		var body []byte
		if ask.posts {
			saying := map[string]string{}
			for name, value := range sent {
				saying[name] = value
			}
			// 「[Opus 5.6] Who writes is known here, where the agent has its name. There the」
			// 「[Opus 5.6] request is the person's, and an agent's words would stand as theirs.」
			if _, writes := sent["text"]; writes {
				text, refused := s.asItsWriterSaysIt(ctx, sent["text"])
				if refused != nil {
					return nil, refused
				}
				saying["text"] = text
			}
			said, err := json.Marshal(saying)
			if err != nil {
				return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
			}
			body = said
		}
		answer := ask.answer()
		if refused := s.askMemoryAt(ctx, peer, path+ask.then, body, answer); refused != nil {
			// 「[Opus 5.6] A memory that is not there names the param it was asked by. This」
			// 「[Opus 5.6] is the peer saying that it keeps none.」
			if refused.GetWhy() == sigil.NotFound && refused.GetParam() == "" {
				refused.Says = governance.Say("the-node-that-keeps-memory-says-it-does-not", "peer", peer.Label, "says", refused.GetSays())
			}
			return nil, refused
		}
		return answer, nil
	}
}

// 「[Opus 5.6] memoryKeeper is the peer that keeps memory, and whether one does rather than」
// 「[Opus 5.6] this node. This node's own is the one it answers with, when it keeps any. A」
// 「[Opus 5.6] request a primary carried here is answered here, and is not sent on.」
func (s *QNTXServer) memoryKeeper(ctx context.Context) (auth.Client, bool, *protocol.Refusal) {
	if s.authHandler == nil || len(s.authHandler.Peers()) == 0 || s.carriedHere(ctx) {
		return auth.Client{}, false, nil
	}
	if _, _, refused := s.memoryKept(); refused.GetWhy() != sigil.NotFound {
		return auth.Client{}, false, nil
	}
	keepers := s.peersThatKeep(keepsMemory)
	if len(keepers) == 0 {
		s.hearAgain(ctx)
		keepers = s.peersThatKeep(keepsMemory)
	}
	switch len(keepers) {
	case 0:
		said := "every one was heard"
		if unheard := s.cards.unheard(s.authHandler.Peers(), s.holdsNoPresence); len(unheard) > 0 {
			said = "not heard: " + strings.Join(unheard, "; ")
		}
		return auth.Client{}, false, &protocol.Refusal{Why: sigil.NotFound, Says: governance.Say("no-node-keeps-memory", "said", said)}
	case 1:
		return keepers[0], true, nil
	}
	var nodes []string
	for _, peer := range keepers {
		nodes = append(nodes, peer.Label)
	}
	return auth.Client{}, false, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("memory-is-kept-by-more-than-one", "nodes", strings.Join(nodes, " and "))}
}

// 「[Opus 5.6] carriedHere is whether this request is one a primary carried to this node:」
// 「[Opus 5.6] its signature names this node as the client (auth.carriedSignature).」
func (s *QNTXServer) carriedHere(ctx context.Context) bool {
	admitted, gated := auth.AdmissionFrom(ctx)
	return s.nodeDID != nil && gated && admitted.ClientDID != "" && admitted.ClientDID == s.nodeDID.DID && admitted.TokenDID != s.nodeDID.DID
}

// 「[Opus 5.6] memoryKeptAtAPeer has memory kept in a vault this node does not keep: the」
// 「[Opus 5.6] node that keeps memory is asked to, or each peer while none does, and the one」
// 「[Opus 5.6] that keeps that vault does. notHere is how this node refused.」
func (s *QNTXServer) memoryKeptAtAPeer(ctx context.Context, name, place string, notHere *protocol.Refusal) (any, *protocol.Refusal) {
	if s.authHandler == nil || len(s.authHandler.Peers()) == 0 || s.carriedHere(ctx) {
		return nil, notHere
	}
	peers := s.authHandler.Peers()
	switch keeper, elsewhere, refused := s.memoryKeeper(ctx); {
	case elsewhere:
		peers = []auth.Client{keeper}
	// 「[Opus 5.6] This node keeps memory, and in no vault of that name.」
	case refused == nil:
		return nil, notHere
	case refused.GetWhy() != sigil.NotFound:
		return nil, refused
	}
	body, err := json.Marshal(map[string]string{"name": name, "place": place})
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	why, said := sigil.NotFound, []string{notHere.GetSays()}
	for _, peer := range peers {
		stores := &protocol.MemoryStores{}
		if refused := s.askMemoryAt(ctx, peer, memoryPath+"/keep", body, stores); refused != nil {
			if refused.GetWhy() != sigil.NotFound {
				why = sigil.Failed
			}
			said = append(said, peer.Label+": "+refused.GetSays())
			continue
		}
		return stores, nil
	}
	return nil, &protocol.Refusal{Why: why, Param: "name", Says: governance.Say("no-node-keeps-the-vault-named", "name", name, "said", strings.Join(said, "; "))}
}

// 「[Opus 5.6] askMemoryAt asks peer for path as the caller, into answer. What it refuses is」
// 「[Opus 5.6] refused here in its own words.」
func (s *QNTXServer) askMemoryAt(ctx context.Context, peer auth.Client, path string, body []byte, answer proto.Message) *protocol.Refusal {
	admitted, gated := auth.AdmissionFrom(ctx)
	if !gated {
		return &protocol.Refusal{Why: sigil.NotAllowed, Says: governance.Say("a-memory-is-written-by-whoever-the")}
	}
	asked := s.authHandler.AskPeerFor(ctx, admitted, peer, path, body, memoryAskWithin, memoryAskBytes)
	if asked.Err != nil {
		return &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("a-node-did-not-answer-about-memory", "peer", peer.Label, "error", asked.Err.Error())}
	}
	if asked.Status != http.StatusOK {
		return refusedByPeer(asked)
	}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(asked.Body, answer); err != nil {
		return &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("a-node-answered-what-is-no-memory", "peer", peer.Label, "error", err.Error())}
	}
	return nil
}
