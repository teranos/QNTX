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

// 「[Opus 5.5] deployKeeper writes one key into the cluster's etcd and reads one.」
type deployKeeper interface {
	Put(key, value string) error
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
			Description: "A deploy asked of a node of the cluster: the mycelia of the machine it runs on puts a project's pull request, or what its pbt follows again.",
			Tags:        []string{"deploy", "mycelia", "etcd"},
			Sigils: []*protocol.Sigil{
				{
					Name: "ask",
					Does: "Asks a node to deploy a pull request of a project, or main again, and waits to say what came of it. The mycelia of the machine that runs the node takes the ask from the cluster's etcd; mycelia runs, on that machine, says what was put.",
					Takes: []*protocol.Param{
						{Name: "node", Required: true, Says: "The node, by its name: the name a machine's pbt gives the project's service there, devkq, or the machine's own name, T."},
						{Name: "project", Required: true, Says: "The project, as owner/name on GitHub: teranos/QNTX."},
						{Name: "pull", Required: true, Says: "The pull request's number, or main for what the node's pbt follows."},
					},
					Gives: []*protocol.Field{
						{Name: "key", Says: "The key in etcd the ask was written to."},
						{Name: "asked", Says: "The number, or main."},
						{Name: "id", Says: "The asking's id, which what came of it carries."},
						{Name: "taken", Says: "Whether the machine's mycelia took the ask within the wait. Not taken, the ask stays in etcd until it does."},
						{Name: "done", Says: "Whether mycelia does what was asked."},
						{Name: "said", Says: "What mycelia said of it, or why it was not taken."},
						{Name: "machine", Says: "The machine whose mycelia took it."},
						{Name: "at", Says: "When it took it, in UTC."},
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
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "node", Says: strconv.Quote(node) + " is no node's name"}
	}
	owner, name, two := strings.Cut(project, "/")
	if !two || !deployNamed(owner) || !deployNamed(name) {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "project", Says: strconv.Quote(project) + " is not owner/name"}
	}
	if pull != "main" {
		if n, err := strconv.ParseUint(pull, 10, 32); err != nil || n == 0 || pull[0] == '0' || len(pull) > 9 {
			return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "pull", Says: strconv.Quote(pull) + " is neither a pull request's number nor main"}
		}
	}
	idBytes := make([]byte, 8)
	if _, err := rand.Read(idBytes); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: "no id was made for the asking: " + err.Error()}
	}
	id := hex.EncodeToString(idBytes)
	keys, err := deployKeysOf(s)
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	defer keys.Close()
	key := "/deploy/" + node + "/" + owner + "/" + name
	done := "/deployed/" + node + "/" + owner + "/" + name
	if err := keys.Put(key, pull+" "+id); err != nil {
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
			answer["said"] = "the asker went before " + node + " took it; the ask stays in etcd until it does"
			return answer, nil
		case <-time.After(deployReadsEvery):
		}
	}
	said := node + " did not take it within " + deployWaits.String() + "; the ask stays in etcd, and the mycelia of the machine that runs " + node + " does it when it reads it"
	if lastErr != nil {
		said += " (what came of it was not read: " + lastErr.Error() + ")"
	}
	answer["said"] = said
	s.logger.Warnw("A deploy asked of a node was not taken within the wait", "key", key, "id", id, "waited", deployWaits.String(), "error", lastErr)
	return answer, nil
}
