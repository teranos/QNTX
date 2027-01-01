package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"time"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
	errors "github.com/teranos/sacred-error"
)

// "the thing i want is easy"
//
// "read a note from obsidian,"
//
// "but i dont want nodes to matter"

// 「[Opus 5.6] The signum of a node that keeps the vault itself, and where it answers its notes」
// 「[Opus 5.6] (QNTX-Provenance, vault/vault.go).」
const (
	vaultSignumName = "vault"
	vaultPath       = "/api/vault/"
	vaultNote       = "note"
	vaultNotes      = "notes"
)

// 「[Opus 5.6] How long the node that keeps the vault is given, and the most of an answer read back.」
const (
	noteAskWithin = 20 * time.Second
	noteAskBytes  = 32 << 20
)

// 「[Opus 5.6] notesSignum is the person's notes, offered by every node, the one that keeps the vault」
// 「[Opus 5.6] too. Who asks names a note, and never the node that has it.」
func (s *QNTXServer) notesSignum() sigil.Signum {
	vault := &protocol.Param{Name: "vault", Says: "The vault, as Obsidian Sync names it; the only one when not sent."}
	return sigil.Signum{
		Signum: &protocol.Signum{
			Name:        "notes",
			Description: "What a person wrote in Obsidian.",
			Tags:        []string{"notes", "obsidian", "vault"},
			Oasf:        []string{"research_knowledge_productivity/knowledge_management/knowledge_base_management"},
			Sigils: []*protocol.Sigil{
				{
					Name: "read",
					Does: "A note from Obsidian, as the person wrote it.",
					Takes: []*protocol.Param{
						{Name: "note", Required: true, Says: "The note, by its name in any case, or by its place in the vault."},
						vault,
					},
					Gives: []*protocol.Field{
						{Name: "path", Says: "The note's place in the vault."},
						{Name: "text", Says: "What the note says."},
						{Name: "modified", Says: "When the copy of the note was last written, in UTC."},
					},
					Http: &protocol.Endpoint{Method: http.MethodGet, Path: "/api/notes/read"},
				},
				{
					Name: "list",
					Does: "Every note in Obsidian, by its place in the vault, or every note under one place of it.",
					Takes: []*protocol.Param{
						{Name: "place", Says: "A folder of the vault, by its place in it; the whole vault when not sent."},
						vault,
					},
					Gives: []*protocol.Field{{Name: "notes", Says: "Each note's place in the vault: its path, ending .md."}},
					Http:  &protocol.Endpoint{Method: http.MethodGet, Path: "/api/notes"},
				},
			},
		},
		Answers: map[string]sigil.Answer{
			"read": func(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
				return s.notesAsked(ctx, vaultNote, map[string]string{"name": sent["vault"], "path": sent["note"]})
			},
			"list": func(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
				return s.notesAsked(ctx, vaultNotes, map[string]string{"name": sent["vault"], "place": sent["place"]})
			},
		},
	}
}

// 「[Opus 5.6] linkedAnswer is what answers a sigil on this node by its signum and its name, if a」
// 「[Opus 5.6] subsystem linked here does: the vault, on the node that keeps it.」
func (s *QNTXServer) linkedAnswer(of, name string) (sigil.Answer, bool) {
	for _, signum := range s.linkedSigna() {
		if signum.GetName() == of {
			answer, held := signum.Answers[name]
			return answer, held
		}
	}
	return nil, false
}

// 「[Opus 5.6] notesAsked is what the vault's sigil of that name answers: here, on a node that keeps the」
// 「[Opus 5.6] vault itself, and else from the node that does, asked as the caller. What it refuses is」
// 「[Opus 5.6] refused here in its own words.」
func (s *QNTXServer) notesAsked(ctx context.Context, name string, asked map[string]string) (any, *protocol.Refusal) {
	if answer, here := s.linkedAnswer(vaultSignumName, name); here {
		held, refusal := answer(ctx, sigil.Sent(asked))
		return held, asNote(refusal)
	}
	caller := sigil.Caller(ctx)
	if caller == nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: "a note is read as whoever asks, and this asking carried no request"}
	}
	admitted, gated := auth.AdmissionFrom(caller.Context())
	if !gated {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: "a note is read as whoever asks, and this came through no gate"}
	}
	return s.notesOfPeer(caller.Context(), admitted, name, asked)
}

// 「[Opus 5.6] nodesNote is what a note of the vault says, when am.toml names a note as」
// 「[Opus 5.6] what the node tells its Node Agent. The node that keeps the vault lets in whom」
// 「[Opus 5.6] its primary carries, and never the primary carrying itself (signedGrant). So it」
// 「[Opus 5.6] is asked as the Node Agent asks it: for ROOT, who it speaks for now.」
func (s *QNTXServer) nodesNote(ctx context.Context, note string) (string, error) {
	admitted := auth.Admitted(auth.LevelRoot)
	admitted.Identity = s.nodeActor()
	asked := map[string]string{"path": note}
	var held any
	var refusal *protocol.Refusal
	if answer, here := s.linkedAnswer(vaultSignumName, vaultNote); here {
		held, refusal = answer(auth.WithAdmission(ctx, admitted), sigil.Sent(asked))
	} else {
		if s.authHandler != nil {
			agent, err := s.authHandler.NodeAgentGrant(s.nodeActor())
			if err != nil {
				return "", errors.Wrap(err, "who the Node Agent speaks for was not read")
			}
			if agent.MintedBy == "" {
				return "", errors.New(governance.Say("this-node-knows-no-root-yet-so"))
			}
			admitted.Identity, admitted.UserID, admitted.DisplayName = agent.MintedBy, agent.MintedByUser, agent.MintedByDisplayName
		}
		held, refusal = s.notesOfPeer(ctx, admitted, vaultNote, asked)
	}
	if refusal != nil {
		return "", errors.Newf("the vault did not give %s: %s", note, refusal.GetSays())
	}
	written, err := json.Marshal(held)
	if err != nil {
		return "", errors.Wrapf(err, "what the vault gave for %s did not marshal", note)
	}
	var read struct {
		Text *string `json:"text"`
	}
	if err := json.Unmarshal(written, &read); err != nil || read.Text == nil {
		return "", errors.Newf("what the vault gave for %s is no note: %s", note, written)
	}
	return *read.Text, nil
}

// 「[Opus 5.5] notesOfPeer is what the vault's sigil of that name answers on the node that」
// 「[Opus 5.5] keeps it, asked as admitted.」
func (s *QNTXServer) notesOfPeer(ctx context.Context, admitted auth.Admission, name string, asked map[string]string) (any, *protocol.Refusal) {
	peer, served := s.peerThatKeeps(keepsNotes)
	if !served && s.authHandler != nil {
		s.hearAgain(ctx)
		peer, served = s.peerThatKeeps(keepsNotes)
	}
	if !served {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: "no node this one knows keeps the vault"}
	}
	query := url.Values{}
	for name, value := range asked {
		if value != "" {
			query.Set(name, value)
		}
	}
	path := vaultPath + name + "?" + query.Encode()
	var answer auth.PeerAnswer
	if peer.Serves(groundNamespace) {
		answer = s.authHandler.AskPeerIn(ctx, admitted, peer, groundNamespace, path, noteAskWithin, noteAskBytes)
	} else {
		answer = s.authHandler.AskPeerFor(ctx, admitted, peer, path, nil, noteAskWithin, noteAskBytes)
	}
	if answer.Err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: "the vault was not read: " + answer.Err.Error()}
	}
	if answer.Status != http.StatusOK {
		return nil, asNote(refusedByPeer(answer))
	}
	var held map[string]any
	if err := json.Unmarshal(answer.Body, &held); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: peer.Label + " answered what is no note: " + err.Error()}
	}
	return held, nil
}

// 「[Opus 5.6] asNote is the refusal as the vault made it, its param by the name it has here.」
func asNote(refused *protocol.Refusal) *protocol.Refusal {
	switch refused.GetParam() {
	case "path":
		refused.Param = "note"
	case "name":
		refused.Param = "vault"
	}
	return refused
}
