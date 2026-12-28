package server

// "isnt all of it alreay owned and covered s a reachtable thing?"

import (
	"context"
	"net/http"
	"strings"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/reach"
	"github.com/teranos/QNTX/server/sigil"
)

// 「[Opus 5.5] askedByPlugin is a sigil a plugin asks over SigilService. It is asked as every」
// 「[Opus 5.5] surface asks one, with the gate inside the asking and every line about the sigil」
// 「[Opus 5.5] over the plugin surface. Within the sigil call storeToken opened, the caller who」
// 「[Opus 5.5] made that call is the one asking. Without one, nobody is, and only what the lines」
// 「[Opus 5.5] open to anyone answers.」
func (s *QNTXServer) askedByPlugin(ctx context.Context, storeToken, signum, name string, arrived map[string]any) (any, *protocol.Refusal) {
	held, refused := s.servedSigil(signum, name)
	if refused != nil {
		return nil, refused
	}
	if !onSurface(held.sigil, reach.OverPlugin) {
		return nil, &protocol.Refusal{Why: sigil.NotAllowed, Says: governance.Say("is-not-asked-over-the-plugin-surface", "signum", signum, "name", name)}
	}
	if storeToken != "" {
		admitted, open := s.admissionOfCall(storeToken)
		if !open {
			return nil, &protocol.Refusal{Why: sigil.NotAllowed, Param: "store_token", Says: governance.Say("store-token-names-no-open-sigil-call", "signum", signum, "name", name)}
		}
		ctx = auth.InProcess(ctx, admitted)
	}
	caller, err := http.NewRequestWithContext(ctx, http.MethodPost, "/"+reach.OverPlugin+"/"+signum+"/"+name, nil)
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("no-asking-of-was-made", "signum", signum, "name", name, "error", err.Error())}
	}
	asked := held.asking(reach.OverPlugin, s.gate, s.reachingOver, caller).Ask(ctx, arrived)
	switch {
	case asked.Rejected != nil:
		return nil, &protocol.Refusal{Why: sigil.NotAllowed, Says: governance.Say("is-not-yours-to-ask", "signum", signum, "name", name, "body", strings.TrimSpace(asked.Rejected.Body))}
	case asked.Refusal != nil:
		return nil, asked.Refusal
	}
	return asked.Answer, nil
}

// 「[Opus 5.5] servedSigil is one sigil the node serves, by its signum and its name, with what」
// 「[Opus 5.5] answers it.」
func (s *QNTXServer) servedSigil(signum, name string) (heldBy, *protocol.Refusal) {
	for _, served := range s.checkedSigna() {
		if served.GetName() != signum {
			continue
		}
		for _, held := range served.GetSigils() {
			if held.GetName() != name {
				continue
			}
			answer, answers := served.Answers[name]
			if !answers {
				return heldBy{}, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("has-nothing-that-answers-it", "signum", signum, "name", name)}
			}
			return heldBy{signum: signum, sigil: held, answer: answer}, nil
		}
	}
	return heldBy{}, &protocol.Refusal{Why: sigil.NotFound, Says: governance.Say("the-node-serves-no-sigil-of", "name", name, "signum", signum)}
}
