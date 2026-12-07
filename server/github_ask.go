package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/plugin/grpc/services"
	"github.com/teranos/QNTX/server/sigil"
	errors "github.com/teranos/sacred-error"
)

// GitHubService through sigils (ADR-048, Its git): what a plugin asks over
// gRPC, asked by operation name, and spent as the App's installation where the
// repository is. Whoever asks holds no GitHub token.

func githubAskSigils() []*protocol.Sigil {
	return []*protocol.Sigil{
		{
			Name: "ask",
			Does: "Asks GitHub one thing through GitHubService, as the App's installation where the repository is: a pull request opened, a branch read, a workflow run listed. github operations lists what can be asked and what each takes.",
			Takes: []*protocol.Param{
				{Name: "operation", Required: true, Says: "The operation, by its name: CreateAPullRequest."},
				{Name: "request", Required: true, Says: "What the operation takes, as a JSON object with GitHub's own names: {\"owner\": \"...\", \"repo\": \"...\"}, and {} for an operation that takes nothing."},
				{Name: "installation", Says: "The App's installation to ask as, by its id, for what it reaches without a repository named. Empty asks as the installation where the repository is."},
			},
			Gives: []*protocol.Field{
				{Name: "answer", Says: "What GitHub answered, as the operation gives it."},
				{Name: "untold", Says: "Empty, or, when the node did not write down that the asker is involved in the pull request asked about: why, and that it is told nothing when the pull request is merged or closed."},
			},
			Http: &protocol.Endpoint{Method: http.MethodPost, Path: githubPath + "/ask"},
		},
		{
			Name:   "operations",
			Does:   "Everything github ask can be asked: each operation's name, where it goes on GitHub and the fields it takes.",
			Answer: "protocol.GitHubOperations",
			Http:   &protocol.Endpoint{Method: http.MethodGet, Path: githubPath + "/operations"},
		},
	}
}

func (g *gitHub) githubAsk(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	operation := sent["operation"]
	// Over MCP every operation is the one tool, github ask: which was asked is
	// what tells a call that was answered from one that was not (6SION).
	mcpAskedOf(ctx).says("operation", operation)
	// TODO(forge): ask and operations expose GitHubService by operation name. They are GitHub's and should say so (sigil names), or each forge lists its own operations.
	// 「[Fable 5.2, Opus 5.5] An agent that asks about a pull request is involved in it (involved.go),」
	// 「[Fable 5.2, Opus 5.5] and is written down before GitHub is asked: an asking that merges it is」
	// 「[Fable 5.2, Opus 5.5] answered after GitHub said it is over, and one GitHub refused was about」
	// 「[Fable 5.2, Opus 5.5] it all the same.」
	var untold error
	pull, named := pullAskedAbout([]byte(sent["request"]), nil)
	if named {
		untold = g.wasInvolved(ctx, operation, pull)
	}
	as := services.AsInstallation(ctx)
	if named := sent["installation"]; named != "" {
		installation, err := strconv.ParseInt(named, 10, 64)
		if err != nil {
			return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "installation", Says: "the installation " + strconv.Quote(named) + " is not an id"}
		}
		as = services.AsInstallationOf(ctx, installation)
	}
	raw, err := g.gitHubService().Ask(as, operation, []byte(sent["request"]))
	var noSuch services.NoSuchOperation
	var notTaken services.NotWhatItTakes
	switch {
	case err == nil:
	case errors.As(err, &noSuch):
		return nil, &protocol.Refusal{Why: sigil.NotFound, Param: "operation", Says: err.Error() + "; github operations lists what it has"}
	case errors.As(err, &notTaken):
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "request", Says: err.Error()}
	default:
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}

	// success and error are GitHubService's own: a failure is the refusal, and
	// what is given is GitHub's answer alone.
	var said struct {
		Success bool   `json:"success"`
		Error   string `json:"error"`
	}
	var answered map[string]any
	for _, into := range []any{&said, &answered} {
		if err := json.Unmarshal(raw, into); err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: "what " + operation + " answered did not read: " + err.Error()}
		}
	}
	if !said.Success {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: operation + ": " + said.Error}
	}
	delete(answered, "success")
	delete(answered, "error")
	// 「[Fable 5.2, Opus 5.5] One the asking opened is named by what GitHub answered.」
	if !named {
		if opened, isOne := pullAskedAbout([]byte(sent["request"]), answered); isOne {
			untold = g.wasInvolved(ctx, operation, opened)
		}
	}
	// 「[Fable 5.2, Opus 5.5] GitHub did what was asked, and that stands: what the node did not keep is said beside it.」
	notKept := ""
	if untold != nil {
		notKept = untold.Error()
	}
	return map[string]any{"answer": answered, "untold": notKept}, nil
}

func (g *gitHub) githubOperations(context.Context, sigil.Sent) (any, *protocol.Refusal) {
	return &protocol.GitHubOperations{Operations: services.GitHubOperations()}, nil
}
