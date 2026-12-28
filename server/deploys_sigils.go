package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/sigil"
)

// "and why not have something like dq {node} {project} {PR} in order to have it talk to Mycelia or etcd or however we want to make the deployment available universally across the cluster"
// "the way to think of etcd is cluster wide right?"
// "really make sure this is good and dependable"
//
// 「[Opus 5.5] A deploy is the key /deploy/<node>/<owner>/<project> in the cluster's etcd, holding
// 「[Opus 5.5] the pull request's number or main and the asking's id. The mycelia of the machine
// 「[Opus 5.5] that runs <node> does it, takes the key out, and writes what came of it under
// 「[Opus 5.5] /deployed/ with that id (Ground-Institute/mycelia deploys.d). The node writes the
// 「[Opus 5.5] key and waits to read what came of it: who may ask is its reach.」」

const deploysPath = "/api/deploys"

// 「[Opus 5.5] How long the node waits for what came of an ask: mycelia reads etcd every pass.」
var deployWaits = 20 * time.Second

// 「[Opus 5.5] How often it reads /deployed/ while it waits.」
var deployReadsEvery = time.Second

// "if we want to keep things longer that is an intentional act, not something the system should decide to just linger on."
//
// 「[Opus 5.6] deployAskStays is how long an ask waits in etcd for its machine: a day. One that was」
// 「[Opus 5.6] off for longer is not handed a deploy nobody thinks of any more.」
const deployAskStays = 24 * time.Hour

// 「[Opus 5.5] deployKeeper writes one key into the cluster's etcd and reads one.」
type deployKeeper interface {
	Put(key, value string, goesAfter time.Duration) error
	// 「[Opus 5.5] What key holds, and whether etcd holds it.」
	Read(key string) (string, bool, error)
	Close()
}

// 「[Opus 5.5] deployKeysOf is the node's etcd, as deploys are kept; a test hands its own.」
var deployKeysOf = func(s *QNTXServer) (deployKeeper, error) { return s.deployKeys() }

func (s *QNTXServer) deploysSignum() sigil.Signum {
	return sigil.Signum{
		Signum: &protocol.Signum{
			Name:        "deploys",
			Description: governance.Say("deploys"),
			Tags:        []string{"deploy", "mycelia", "etcd"},
			Sigils: []*protocol.Sigil{
				{
					Name: "ask",
					Does: governance.Say("deploys-ask"),
					Takes: []*protocol.Param{
						{Name: "node", Required: true, Says: governance.Say("deploys-ask-node")},
						{Name: "project", Required: true, Says: governance.Say("deploys-ask-project")},
						{Name: "pull", Required: true, Says: governance.Say("deploys-ask-pull")},
					},
					Gives: []*protocol.Field{
						{Name: "key", Says: governance.Say("deploys-ask-key")},
						{Name: "asked", Says: governance.Say("deploys-ask-asked")},
						{Name: "id", Says: governance.Say("deploys-ask-id")},
						{Name: "taken", Says: governance.Say("deploys-ask-taken")},
						{Name: "done", Says: governance.Say("deploys-ask-done")},
						{Name: "said", Says: governance.Say("deploys-ask-said")},
						{Name: "machine", Says: governance.Say("deploys-ask-machine")},
						{Name: "at", Says: governance.Say("deploys-ask-at")},
					},
					Http: &protocol.Endpoint{Method: http.MethodPost, Path: deploysPath},
				},
			},
		},
		Answers: map[string]sigil.Answer{"ask": s.deploysAsk},
	}
}

// 「[Opus 5.5] A name mycelia takes in a key: a-z, A-Z, 0-9, '.', '_' and '-', no dot first, 100
// 「[Opus 5.5] at most, as GitHub names an owner and a repository.」」
func deployNamed(s string) bool {
	if s == "" || len(s) > 100 || s[0] == '.' {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// 「[Opus 5.5] What came of an asking, as mycelia writes it under /deployed/.」
type deployOutcome struct {
	ID      string `json:"id"`
	Asked   string `json:"asked"`
	Done    bool   `json:"done"`
	Said    string `json:"said"`
	At      string `json:"at"`
	Machine string `json:"machine"`
}

func (s *QNTXServer) deploysAsk(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	node, project, pull := strings.TrimSpace(sent["node"]), strings.TrimSpace(sent["project"]), strings.TrimSpace(sent["pull"])
	if !deployNamed(node) {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "node", Says: governance.Say("is-no-nodes-name", "node", strconv.Quote(node))}
	}
	owner, name, two := strings.Cut(project, "/")
	if !two || !deployNamed(owner) || !deployNamed(name) {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "project", Says: governance.Say("is-not-owner-name", "project", strconv.Quote(project))}
	}
	if pull != "main" {
		if n, err := strconv.ParseUint(pull, 10, 32); err != nil || n == 0 || pull[0] == '0' || len(pull) > 9 {
			return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "pull", Says: governance.Say("is-neither-a-pull-requests-number-nor", "pull", strconv.Quote(pull))}
		}
	}
	idBytes := make([]byte, 8)
	if _, err := rand.Read(idBytes); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("no-id-was-made-for-the-asking", "error", err.Error())}
	}
	id := hex.EncodeToString(idBytes)
	keys, err := deployKeysOf(s)
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	defer keys.Close()
	key := "/deploy/" + node + "/" + owner + "/" + name
	done := "/deployed/" + node + "/" + owner + "/" + name
	if err := keys.Put(key, pull+" "+id, deployAskStays); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	s.logger.Infow("A deploy was asked of a node in etcd", "key", key, "asked", pull, "id", id)

	answer := map[string]any{"key": key, "asked": pull, "id": id, "taken": false, "done": false}
	// 「[Opus 5.5] What came of it is read until it carries this asking's id. What an earlier」
	// 「[Opus 5.5] asking came to is still there before it, under another id.」
	deadline := time.Now().Add(deployWaits)
	var lastErr error
	for {
		held, there, err := keys.Read(done)
		lastErr = err
		if err == nil && there {
			var came deployOutcome
			if json.Unmarshal([]byte(held), &came) == nil && came.ID == id {
				answer["taken"] = true
				answer["done"] = came.Done
				answer["said"] = came.Said
				answer["machine"] = came.Machine
				answer["at"] = came.At
				s.logger.Infow("A deploy asked of a node was taken", "key", key, "id", id, "done", came.Done, "machine", came.Machine, "said", came.Said)
				return answer, nil
			}
		}
		if !time.Now().Before(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			answer["said"] = "the asker went before " + node + " took it; the ask stays in etcd until it does, for a day at the most"
			return answer, nil
		case <-time.After(deployReadsEvery):
		}
	}
	said := node + " did not take it within " + deployWaits.String() + "; the ask stays in etcd for a day, and the mycelia of the machine that runs " + node + " does it when it reads it"
	if lastErr != nil {
		said += " (what came of it was not read: " + lastErr.Error() + ")"
	}
	answer["said"] = said
	s.logger.Warnw("A deploy asked of a node was not taken within the wait", "key", key, "id", id, "waited", deployWaits.String(), "error", lastErr)
	return answer, nil
}
