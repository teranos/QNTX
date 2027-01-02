package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/teranos/QNTX/server/auth"
)

// "can't you stop trying to reinvent things for where there is a standardised industry who has already agreed on what things should mean ?"
// "let's target k8s for real as a thing to be compat with."
// "we are just saying that we will be building hy in a way that it could work with kubernetes if i wanted to."
// "now make our own nodes answer in that shape"
//
// 「[Fable 5.2] A node answers Kubernetes's own paths for nodes with Kubernetes's own objects: a NodeList of」
// 「[Fable 5.2] itself and every peer, and one Node by its name. Each node says its own Node, and the node asked」
// 「[Fable 5.2] hands on what each peer said (auth.(*Handler).AskPeer). What reads a Kubernetes reads this.」
const (
	kubeNodesPath = "/api/v1/nodes"
	kubeNodePath  = "/api/v1/nodes/{name}"
)

// 「[Fable 5.2] The fields of core/v1 Node this node fills in, spelled as Kubernetes spells them.」
type kubeNode struct {
	Kind       string         `json:"kind"`
	APIVersion string         `json:"apiVersion"`
	Metadata   kubeNamed      `json:"metadata"`
	Spec       struct{}       `json:"spec"`
	Status     kubeNodeStatus `json:"status"`
}

type kubeNamed struct {
	Name string `json:"name"`
}

type kubeNodeStatus struct {
	Conditions []kubeCondition `json:"conditions"`
	NodeInfo   *kubeNodeInfo   `json:"nodeInfo,omitempty"`
}

type kubeCondition struct {
	Type               string     `json:"type"`
	Status             string     `json:"status"`
	Reason             string     `json:"reason"`
	Message            string     `json:"message"`
	LastHeartbeatTime  *time.Time `json:"lastHeartbeatTime,omitempty"`
	LastTransitionTime *time.Time `json:"lastTransitionTime,omitempty"`
}

type kubeNodeInfo struct {
	OperatingSystem string `json:"operatingSystem"`
	Architecture    string `json:"architecture"`
}

type kubeNodeList struct {
	Kind       string            `json:"kind"`
	APIVersion string            `json:"apiVersion"`
	Metadata   struct{}          `json:"metadata"`
	Items      []json.RawMessage `json:"items"`
}

// 「[Fable 5.2] kubeStatus is Kubernetes's Status, which it answers in place of what was asked for.」
type kubeStatus struct {
	Kind       string `json:"kind"`
	APIVersion string `json:"apiVersion"`
	Status     string `json:"status"`
	Message    string `json:"message"`
	Reason     string `json:"reason"`
	Code       int    `json:"code"`
}

// 「[Fable 5.2] The reasons a Node's Ready condition carries here. Kubernetes leaves a reason to whoever sets」
// 「[Fable 5.2] the condition: one word, in CamelCase.」
const (
	kubeReasonAnswered     = "NodeAnswered"
	kubeReasonAway         = "NodeAway"
	kubeReasonDidNotAnswer = "NodeDidNotAnswer"
	kubeReasonRefused      = "NodeRefused"
	kubeReasonNotANode     = "NodeAnsweredNoNode"
)

func (s *QNTXServer) kubeName() string {
	if s.deps == nil || s.deps.cfg == nil {
		return ""
	}
	return s.deps.cfg.Node.Name
}

// "are you saying you want to rename all nodes ? or just how it answers to hy ?"
//
// 「[Opus 5.6] kubeNameOf is a node's name as Kubernetes takes one, which has no upper case: Q is q in these」
// 「[Opus 5.6] answers, and Q everywhere else. Who asks may spell it either way.」
func kubeNameOf(name string) string { return strings.ToLower(name) }

// 「[Fable 5.2] kubeOwnNode is this node as it says itself: it answers, so it is Ready, since it began.」
// 「[Fable 5.2] Its times are spelled as Kubernetes spells a time: UTC, to the second.」
func (s *QNTXServer) kubeOwnNode(now time.Time) kubeNode {
	now, since := now.UTC().Truncate(time.Second), s.startedAt.UTC().Truncate(time.Second)
	return kubeNode{
		Kind: "Node", APIVersion: "v1",
		Metadata: kubeNamed{Name: kubeNameOf(s.kubeName())},
		Status: kubeNodeStatus{
			Conditions: []kubeCondition{{
				Type: "Ready", Status: "True", Reason: kubeReasonAnswered,
				Message:           "the node answered this itself",
				LastHeartbeatTime: &now, LastTransitionTime: &since,
			}},
			NodeInfo: &kubeNodeInfo{OperatingSystem: runtime.GOOS, Architecture: runtime.GOARCH},
		},
	}
}

// 「[Fable 5.2] kubeUnknown is a peer nothing was heard from: Ready is Unknown, as Kubernetes has it for a node」
// 「[Fable 5.2] it does not hear, with why in its own words.」
func kubeUnknown(name, reason, message string) kubeNode {
	return kubeNode{
		Kind: "Node", APIVersion: "v1",
		Metadata: kubeNamed{Name: kubeNameOf(name)},
		Status:   kubeNodeStatus{Conditions: []kubeCondition{{Type: "Ready", Status: "Unknown", Reason: reason, Message: message}}},
	}
}

// 「[Fable 5.2] kubePeerNode is the Node a peer said of itself, as it said it. A peer that did not say one is」
// 「[Fable 5.2] a Node whose Ready is Unknown, and the message is all of why.」
func (s *QNTXServer) kubePeerNode(r *http.Request, admitted auth.Admission, peer auth.Client) json.RawMessage {
	answer := s.authHandler.AskPeer(r.Context(), admitted, peer, kubeNodesPath+"/"+peer.Label)
	unknown := func(reason, message string) json.RawMessage {
		said, _ := json.Marshal(kubeUnknown(peer.Label, reason, message))
		return said
	}
	switch {
	case answer.Err != nil && s.holdsNoPresence(peer):
		return unknown(kubeReasonAway, fmt.Sprintf("%s holds no presence, and did not answer: %v", peer.Label, answer.Err))
	case answer.Err != nil:
		return unknown(kubeReasonDidNotAnswer, answer.Err.Error())
	case answer.Status != http.StatusOK:
		return unknown(kubeReasonRefused, fmt.Sprintf("%s answered %d: %s", peer.Label, answer.Status, strings.TrimSpace(string(answer.Body))))
	}
	if message := kubeNotTheNode(peer.Label, answer.Body); message != "" {
		return unknown(kubeReasonNotANode, message)
	}
	return answer.Body
}

// 「[Opus 5.6] kubeNotTheNode is why body is not the Node asked for, and empty when it is. A peer from before」
// 「[Opus 5.6] kubeNameOf says its name as its config has it, so the case of it is not held against it.」
func kubeNotTheNode(asked string, body []byte) string {
	var said struct {
		Kind     string    `json:"kind"`
		Metadata kubeNamed `json:"metadata"`
	}
	if err := json.Unmarshal(body, &said); err != nil {
		return fmt.Sprintf("%s answered what is no JSON (%v): %s", asked, err, body)
	}
	if said.Kind != "Node" || kubeNameOf(said.Metadata.Name) != kubeNameOf(asked) {
		return fmt.Sprintf("%s was asked for the Node %q, and answered the %s %q", asked, asked, said.Kind, said.Metadata.Name)
	}
	return ""
}

// 「[Fable 5.2] kubeNodes is GET /api/v1/nodes: this node, then each peer, every peer asked at once.」
func (s *QNTXServer) kubeNodes(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	own, err := json.Marshal(s.kubeOwnNode(time.Now()))
	if err != nil {
		s.kubeFailed(w, http.StatusInternalServerError, "InternalError", fmt.Sprintf("this node's own Node is no JSON: %v", err))
		return
	}
	list := kubeNodeList{Kind: "NodeList", APIVersion: "v1", Items: []json.RawMessage{own}}
	if admitted, asked := auth.AdmissionFrom(r.Context()); asked && s.authHandler != nil {
		peers := s.authHandler.Peers()
		said := make([]json.RawMessage, len(peers))
		var asking sync.WaitGroup
		for i, peer := range peers {
			asking.Go(func() { said[i] = s.kubePeerNode(r, admitted, peer) })
		}
		asking.Wait()
		list.Items = append(list.Items, said...)
	}
	respond(w, s.logger, http.StatusOK, list)
}

// 「[Fable 5.2] kubeNode is GET /api/v1/nodes/{name}: this node's own by its own name, a peer's by the」
// 「[Fable 5.2] peer's. A name nobody goes by is Kubernetes's NotFound.」
func (s *QNTXServer) kubeNode(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	name := r.PathValue("name")
	if kubeNameOf(name) == kubeNameOf(s.kubeName()) {
		respond(w, s.logger, http.StatusOK, s.kubeOwnNode(time.Now()))
		return
	}
	if admitted, asked := auth.AdmissionFrom(r.Context()); asked && s.authHandler != nil {
		for _, peer := range s.authHandler.Peers() {
			if kubeNameOf(peer.Label) == kubeNameOf(name) {
				w.Header().Set("Content-Type", "application/json")
				deliver(w, s.logger, s.kubePeerNode(r, admitted, peer), "the Node of "+name)
				return
			}
		}
	}
	s.kubeFailed(w, http.StatusNotFound, "NotFound", fmt.Sprintf("nodes %q not found", name))
}

func (s *QNTXServer) kubeFailed(w http.ResponseWriter, code int, reason, message string) {
	respond(w, s.logger, code, kubeStatus{Kind: "Status", APIVersion: "v1", Status: "Failure", Message: message, Reason: reason, Code: code})
}
