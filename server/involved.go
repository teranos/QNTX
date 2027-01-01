package server

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
	errors "github.com/teranos/sacred-error"
)

// "「[Opus 5.5] IF WE KNOW SESSION A WAS INVOLVED, THATS WHY WE KNOW WHERE TO SEND」"
// "「[Opus 5.5] IF SESSION A AND B ARE INVOLVED, THEY EACH GET THE PR ADDED ONTO THERI COLLECTION」"
// "「[Opus 5.5] SO THEY KNOW DURING THE NEXT WAKE」"
// "「[Opus 5.5] NO, ANY ONE THAT WAKES. PR MERGE UPDATES DONT WAKE PER SE, THEY GET COLLECTED ON A WAKING COLLECTION」"
//
// 「[Fable 5.2] A session is involved in a pull request when it asked GitHub about it」
// 「[Fable 5.2] through the node (github ask): the node writes that down. When the pull」
// 「[Fable 5.2] request is merged or closed, that is collected for each session that was」
// 「[Fable 5.2] involved, as something that wakes nobody: they know at their next wake.」

// 「[Fable 5.2] involvedIn is what the lines about who was involved in one pull request are」
// 「[Fable 5.2] about, the pull request by its name after it: owner/repo#n. Each line's」
// 「[Fable 5.2] predicate is one agent's DID.」
const involvedIn = "INVOLVED IN "

// 「[Fable 5.2] pullAskedAbout is the pull request an asking of GitHub is about, by its」
// 「[Fable 5.2] name, owner/repo#n: what was asked names it, or, for one that was opened by」
// 「[Fable 5.2] the asking, what GitHub answered does.」
func pullAskedAbout(request []byte, answered map[string]any) (string, bool) {
	var asked map[string]any
	if err := json.Unmarshal(request, &asked); err != nil {
		return "", false
	}
	owner, _ := asked["owner"].(string)
	repo, _ := asked["repo"].(string)
	if owner == "" || repo == "" {
		return "", false
	}
	// 「[Fable 5.2, Opus 5.5] GitHubService reads what is asked as protobuf's JSON: a field by GitHub's」
	// 「[Fable 5.2, Opus 5.5] name or by its other spelling, and a number as one or in a string.」
	number := numberSaid(asked["pull_number"])
	for _, spelled := range []string{"pullNumber", "issue_number", "issueNumber"} {
		if number == 0 {
			number = numberSaid(asked[spelled])
		}
	}
	if number == 0 {
		// 「[Fable 5.2] Opened by this asking: GitHub answers its number, and that it is a pull request by its head.」
		if _, opened := answered["head"]; opened {
			number = numberSaid(answered["number"])
		}
	}
	if number == 0 {
		// 「[Fable 5.2, Opus 5.5] A review comment read or changed: GitHub answers the pull request it is on, as .../pulls/<n>.」
		for _, spelled := range []string{"pull_request_url", "pullRequestUrl"} {
			if url, said := answered[spelled].(string); said && number == 0 {
				if at := strings.LastIndex(url, "/pulls/"); at >= 0 {
					number = numberSaid(url[at+len("/pulls/"):])
				}
			}
		}
	}
	if number <= 0 {
		return "", false
	}
	return owner + "/" + repo + "#" + strconv.FormatInt(number, 10), true
}

// 「[Fable 5.2, Opus 5.5] numberSaid is a number as JSON holds it, or as protobuf's JSON writes one of」
// 「[Fable 5.2, Opus 5.5] 64 bits: in a string. What is neither is none.」
func numberSaid(said any) int64 {
	switch is := said.(type) {
	case float64:
		return int64(is)
	case string:
		if number, err := strconv.ParseInt(is, 10, 64); err == nil {
			return number
		}
	}
	return 0
}

// 「[Fable 5.2] theAgentAsking is the DID of the agent that asks in ctx, by a key of its」
// 「[Fable 5.2] own, and empty where a person asks or nobody the node admitted.」
func theAgentAsking(ctx context.Context) string {
	caller := sigil.Caller(ctx)
	if caller == nil {
		return ""
	}
	admitted, gated := auth.AdmissionFrom(caller.Context())
	if !gated {
		return ""
	}
	did, aPerson := itsOwnDID(admitted)
	if aPerson != nil {
		return ""
	}
	return did
}

// 「[Fable 5.2, Opus 5.5] involvedKey is what the lines about one pull request are kept under. GitHub」
// 「[Fable 5.2, Opus 5.5] names a repository in any case, and what was asked may name it in another」
// 「[Fable 5.2, Opus 5.5] than GitHub does when it says the pull request is over: it is kept in one.」
func involvedKey(kind, pull string) string {
	return kind + strings.ToLower(pull)
}

// 「[Fable 5.2] wasInvolved writes down that the agent asking in ctx asked GitHub about a」
// 「[Fable 5.2, Opus 5.5] pull request, and answers what was not written down: an agent that is not」
// 「[Fable 5.2, Opus 5.5] written down is told nothing when the pull request is over.」
func (g *gitHub) wasInvolved(ctx context.Context, operation, pull string) error {
	did := theAgentAsking(ctx)
	if did == "" {
		return nil
	}
	// 「[Fable 5.2, Opus 5.5] Written down once: an agent that asks about it a hundred times is one line.」
	if known, err := newestLines(g.host.nodeRecords().s, involvedKey(involvedIn, pull), "who was involved in a pull request"); err == nil {
		if _, already := known[did]; already {
			return nil
		}
	}
	if err := g.host.nodeRecords().nodeRecord(did, involvedKey(involvedIn, pull), did, "_", map[string]any{"operation": operation}); err != nil {
		g.host.log().Errorw("That an agent was involved in a pull request was not written down: it is told nothing when it is merged",
			"pull", pull, "agent", did, "operation", operation, "error", err)
		return errors.Wrapf(err, "that you were involved in %s was not written down, so you are told nothing when it is merged or closed", pull)
	}
	return nil
}

// 「[Fable 5.2] collectedForDID is whose collection an agent's DID names: the Node Agent's,」
// 「[Fable 5.2] or that of the session that holds a name by it. No name held, there is」
// 「[Fable 5.2, Opus 5.5] nowhere the node delivers to. Names that were not read are an error, and」
// 「[Fable 5.2, Opus 5.5] not a session without one.」
func (s *QNTXServer) collectedForDID(did string) (collectedFor, bool, error) {
	if s.nodeAgent != nil && s.nodeAgent.did == did {
		return collectedFor{DID: did, Called: s.calledInMemory(s.nodeAgent.home), Model: s.theNodeAgentsModel()}, true, nil
	}
	names, err := s.agentNames()
	if err != nil {
		return collectedFor{}, false, errors.Wrapf(err, "the names agents hold were not read, so whose %s is is not known", did)
	}
	if at := slices.IndexFunc(names, func(kept agentName) bool { return kept.did == did && !kept.let }); at >= 0 {
		return collectedFor{DID: did, Called: names[at].name, Tenant: names[at].name}, true, nil
	}
	return collectedFor{}, false, nil
}

// 「[Fable 5.2, Opus 5.5] toldOver is what the lines about who was told a pull request is over are」
// 「[Fable 5.2, Opus 5.5] about, the pull request after it. Each line's predicate is one agent's DID,」
// 「[Fable 5.2, Opus 5.5] and it says which closing it was told of.」
const toldOver = "TOLD OVER "

// 「[Fable 5.2, Opus 5.5] tellingOver is held for the whole of one telling: GitHub delivering the same」
// 「[Fable 5.2, Opus 5.5] closing twice tells each session once.」
var tellingOver sync.Mutex

// 「[Fable 5.2] pullIsOver collects, for each session that was involved in a pull request,」
// 「[Fable 5.2, Opus 5.5] that it was merged or closed. It wakes nobody. closedAt is GitHub's time of」
// 「[Fable 5.2, Opus 5.5] this closing, which names it: a session is told of one closing once, however」
// 「[Fable 5.2, Opus 5.5] often GitHub delivers it, and one that was not told is told when GitHub」
// 「[Fable 5.2, Opus 5.5] delivers it again. A pull request opened again and closed again is another」
// 「[Fable 5.2, Opus 5.5] closing.」
func (s *QNTXServer) pullIsOver(subject, title, link, closedAt string, merged bool) error {
	tellingOver.Lock()
	defer tellingOver.Unlock()
	involved, err := newestLines(s, involvedKey(involvedIn, subject), "who was involved in a pull request")
	if err != nil {
		return err
	}
	were, err := newestLines(s, involvedKey(toldOver, subject), "who was told a pull request is over")
	if err != nil {
		return err
	}
	over := governance.Say("pull-closed", "pull", subject)
	if merged {
		over = governance.Say("pull-merged", "pull", subject)
	}
	failed := []string{}
	for did := range involved {
		if line, was := were[did]; was {
			if of, _ := line.Attributes["closed_at"].(string); of == closedAt {
				continue
			}
		}
		to, held, err := s.collectedForDID(did)
		if err != nil {
			failed = append(failed, err.Error())
			continue
		}
		if !held {
			s.logger.Infow("A session that was involved in a pull request holds no name now: it is told nothing of it", "pull", subject, "agent", did)
			continue
		}
		if err := s.collectGitHubs(to, governance.Together(": ", over, title+"\n"+link)); err != nil {
			failed = append(failed, err.Error())
			continue
		}
		if err := s.nodeRecords().nodeRecord(s.nodeActor(), involvedKey(toldOver, subject), did, "_", map[string]any{"closed_at": closedAt, "merged": merged}); err != nil {
			// 「[Fable 5.2, Opus 5.5] Collected and not written down: delivered again, GitHub's closing is collected twice for this one.」
			s.logger.Errorw("That a session was told a pull request is over was not written down", "pull", subject, "agent", did, "error", err)
		}
	}
	if len(failed) > 0 {
		slices.Sort(failed)
		return errors.Newf("%s is over, and not every session involved in it was told: %s", subject, strings.Join(failed, "; "))
	}
	return nil
}
