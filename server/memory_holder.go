package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/teranos/QNTX/ats/ucan"
	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
	errors "github.com/teranos/sacred-error"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// "but i dont want nodes to matter"
//
// 「[Opus 5.6] Memory is kept by one node of the cluster, the one that keeps the vault. The」
// 「[Opus 5.6] node people log in at says which in a line it signs, K is memory/keep of Q by」
// 「[Opus 5.6] Q, and asks that node whatever it is asked about memory. The line is a UCAN,」
// 「[Opus 5.6] so a node that is handed it can check it without asking who said it.」

// 「[Opus 5.6] memoryKeeping is what a node that keeps memory is, in the line that says so.」
const memoryKeeping = "memory/keep"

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
// 「[Opus 5.6] this node. A request a primary carried here is answered here: it was sent to」
// 「[Opus 5.6] the node that keeps memory, and is not sent on.」
func (s *QNTXServer) memoryKeeper(ctx context.Context) (auth.Client, bool, *protocol.Refusal) {
	if s.nodeDID == nil || s.authHandler == nil || s.carriedHere(ctx) {
		return auth.Client{}, false, nil
	}
	lines, err := s.memoryKeepers()
	if err != nil {
		return auth.Client{}, false, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	switch len(lines) {
	case 0:
		if len(s.authHandler.Peers()) > 0 {
			if vault, err := s.nodeRecords().MemoryVault(); err == nil && vault.Memory == "" {
				return auth.Client{}, false, &protocol.Refusal{Why: sigil.NotFound, Says: governance.Say("no-node-keeps-memory")}
			}
		}
		return auth.Client{}, false, nil
	case 1:
		peer, known := s.peerByDID(lines[0].Is)
		if !known {
			return auth.Client{}, false, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("memory-is-kept-by-no-peer", "did", lines[0].Is)}
		}
		return peer, true, nil
	}
	var nodes []string
	for _, line := range lines {
		called := line.Is
		if peer, known := s.peerByDID(line.Is); known {
			called = peer.Label
		}
		nodes = append(nodes, called)
	}
	return auth.Client{}, false, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("memory-is-kept-by-more-than-one", "nodes", strings.Join(nodes, " and "))}
}

// 「[Opus 5.6] carriedHere is whether this request is one a primary carried to this node:」
// 「[Opus 5.6] its signature names this node as the client (auth.carriedSignature).」
func (s *QNTXServer) carriedHere(ctx context.Context) bool {
	admitted, gated := auth.AdmissionFrom(ctx)
	return gated && admitted.ClientDID != "" && admitted.ClientDID == s.nodeDID.DID && admitted.TokenDID != s.nodeDID.DID
}

func (s *QNTXServer) peerByDID(did string) (auth.Client, bool) {
	for _, peer := range s.authHandler.Peers() {
		if peer.DID == did {
			return peer, true
		}
	}
	return auth.Client{}, false
}

// 「[Opus 5.6] memoryKeepers is each line this node signed that says who keeps memory, and」
// 「[Opus 5.6] holds now.」
func (s *QNTXServer) memoryKeepers() ([]ucan.Line, error) {
	kept, err := s.carriedLines(s.held.ReadTheNodesOwnRecords(), s.nodeDID.DID)
	if err != nil {
		return nil, errors.Wrap(err, "which node keeps memory was not read")
	}
	return kept.GivenBy(s.nodeDID.DID, memoryKeeping), nil
}

// 「[Opus 5.6] memoryIsKeptBy signs that the node of did keeps memory, and takes back that」
// 「[Opus 5.6] any other does. No did is this node itself, which needs no line.」
//
// 「[Opus 5.6] The new line is written first: between the two writes memory is refused as」
// 「[Opus 5.6] kept by two, and never answered as kept by none.」
func (s *QNTXServer) memoryIsKeptBy(did string) error {
	if s.nodeDID == nil {
		return nil
	}
	lines, err := s.memoryKeepers()
	if err != nil {
		return err
	}
	store, now := s.held.TheNodesOwnRecords(), time.Now()
	said := false
	for _, line := range lines {
		said = said || line.Is == did
	}
	if did != "" && !said {
		line, err := ucan.Give(s.nodeDID.PrivateKey, did, memoryKeeping)
		if err != nil {
			return err
		}
		if err := store.CreateAttestation(line.As(s.nodeDID.DID, now)); err != nil {
			return errors.Wrapf(err, "that %s keeps memory was not written", did)
		}
	}
	for _, line := range lines {
		if line.Is == did {
			continue
		}
		back, err := ucan.TakeBack(s.nodeDID.PrivateKey, line)
		if err != nil {
			return err
		}
		if err := store.CreateAttestation(back.As(s.nodeDID.DID, now)); err != nil {
			return errors.Wrapf(err, "that %s keeps memory no more was not written", line.Is)
		}
	}
	return nil
}

// 「[Opus 5.6] memoryKeptAtAPeer has memory kept in a vault this node does not keep: each」
// 「[Opus 5.6] peer is asked to, the one that keeps memory now first, and the one that keeps」
// 「[Opus 5.6] that vault does. notHere is how this node refused.」
func (s *QNTXServer) memoryKeptAtAPeer(ctx context.Context, name, place string, notHere *protocol.Refusal) (any, *protocol.Refusal) {
	if s.nodeDID == nil || s.authHandler == nil || s.carriedHere(ctx) || len(s.authHandler.Peers()) == 0 {
		return nil, notHere
	}
	lines, err := s.memoryKeepers()
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	var now, others []auth.Client
	for _, peer := range s.authHandler.Peers() {
		keeps := false
		for _, line := range lines {
			keeps = keeps || line.Is == peer.DID
		}
		if keeps {
			now = append(now, peer)
		} else {
			others = append(others, peer)
		}
	}
	body, err := json.Marshal(map[string]string{"name": name, "place": place})
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	why, said := sigil.NotFound, []string{notHere.GetSays()}
	for _, peer := range append(now, others...) {
		stores := &protocol.MemoryStores{}
		if refused := s.askMemoryAt(ctx, peer, memoryPath+"/keep", body, stores); refused != nil {
			if refused.GetWhy() != sigil.NotFound {
				why = sigil.Failed
			}
			said = append(said, peer.Label+": "+refused.GetSays())
			continue
		}
		if err := s.memoryIsKeptBy(peer.DID); err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
		}
		// 「[Opus 5.6] What this node kept before is kept there now, and is in step with」
		// 「[Opus 5.6] nothing here (memory_sync.go).」
		if vault, err := s.nodeRecords().MemoryVault(); err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
		} else if vault.Memory != "" {
			if err := s.nodeRecords().SetMemoryVault(actorOf(ctx), memoryVault{}); err != nil {
				return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
			}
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
