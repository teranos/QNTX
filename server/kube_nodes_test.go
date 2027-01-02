package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	appcfg "github.com/teranos/QNTX/internal/config"
	"go.uber.org/zap"
)

func kubeServer(name string) *QNTXServer {
	cfg := &appcfg.Config{}
	cfg.Node.Name = name
	return &QNTXServer{deps: &serverDependencies{cfg: cfg}, logger: zap.NewNop().Sugar(),
		startedAt: time.Date(2027, 1, 1, 22, 0, 0, 0, time.UTC)}
}

// 「[Fable 5.2] A node with no peers answers a NodeList of itself, Ready since it began.」
func TestKubeNodesOfANodeAlone(t *testing.T) {
	s := kubeServer("L")
	w := httptest.NewRecorder()
	s.kubeNodes(w, httptest.NewRequest(http.MethodGet, kubeNodesPath, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("answered %d: %s", w.Code, w.Body)
	}
	var list struct {
		Kind, APIVersion string
		Items            []struct {
			Kind     string
			Metadata struct{ Name string }
			Status   struct {
				Conditions []struct {
					Type, Status, Reason string
					LastTransitionTime   time.Time
				}
				NodeInfo struct{ OperatingSystem, Architecture string }
			}
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("the answer is no JSON: %v: %s", err, w.Body)
	}
	if list.Kind != "NodeList" || list.APIVersion != "v1" || len(list.Items) != 1 {
		t.Fatalf("answered %s %s of %d, want a v1 NodeList of 1: %s", list.APIVersion, list.Kind, len(list.Items), w.Body)
	}
	node := list.Items[0]
	if node.Kind != "Node" || node.Metadata.Name != "l" {
		t.Errorf("the item is the %s %q, want the Node l", node.Kind, node.Metadata.Name)
	}
	if len(node.Status.Conditions) != 1 {
		t.Fatalf("it has %d conditions, want 1: %s", len(node.Status.Conditions), w.Body)
	}
	ready := node.Status.Conditions[0]
	if ready.Type != "Ready" || ready.Status != "True" || ready.Reason != kubeReasonAnswered || !ready.LastTransitionTime.Equal(s.startedAt) {
		t.Errorf("its condition is %+v, want Ready=True, %s, since %s", ready, kubeReasonAnswered, s.startedAt)
	}
	if node.Status.NodeInfo.OperatingSystem == "" || node.Status.NodeInfo.Architecture == "" {
		t.Errorf("its nodeInfo is %+v, want an operating system and an architecture", node.Status.NodeInfo)
	}
}

// 「[Fable 5.2] Its own name is its own Node; a name nobody goes by is Kubernetes's NotFound.」
func TestKubeNodeByName(t *testing.T) {
	s := kubeServer("L")
	ask := func(name string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, kubeNodesPath+"/"+name, nil)
		r.SetPathValue("name", name)
		w := httptest.NewRecorder()
		s.kubeNode(w, r)
		return w
	}
	// 「[Opus 5.6] A peer asks by the name its config has, and hy by the one it was answered.」
	for _, spelled := range []string{"L", "l"} {
		own := ask(spelled)
		var node struct {
			Kind     string
			Metadata struct{ Name string }
		}
		if err := json.Unmarshal(own.Body.Bytes(), &node); err != nil || own.Code != http.StatusOK || node.Kind != "Node" || node.Metadata.Name != "l" {
			t.Errorf("asked for %s it answered %d %s (%v), want the Node l", spelled, own.Code, own.Body, err)
		}
	}
	gone := ask("nobody")
	var status kubeStatus
	if err := json.Unmarshal(gone.Body.Bytes(), &status); err != nil {
		t.Fatalf("asked for nobody it answered no JSON: %v: %s", err, gone.Body)
	}
	if gone.Code != http.StatusNotFound || status.Kind != "Status" || status.Reason != "NotFound" || status.Code != http.StatusNotFound {
		t.Errorf("asked for nobody it answered %d %+v, want 404 and a Status of NotFound", gone.Code, status)
	}
}

// 「[Fable 5.2] A peer nothing was heard from is a Node whose Ready is Unknown, and says why in full.」
func TestKubeUnknown(t *testing.T) {
	said, err := json.Marshal(kubeUnknown("T", kubeReasonDidNotAnswer, "T did not answer: context deadline exceeded"))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"kind":"Node","apiVersion":"v1","metadata":{"name":"t"},"spec":{},"status":{"conditions":[{"type":"Ready","status":"Unknown","reason":"NodeDidNotAnswer","message":"T did not answer: context deadline exceeded"}]}}`
	if string(said) != want {
		t.Errorf("said\n%s\nwant\n%s", said, want)
	}
}

// 「[Opus 5.6] A peer is the Node asked for whether it says its name as Kubernetes takes it or, from before」
// 「[Opus 5.6] that, as its config has it. Another node is not, and neither is what is no Node.」
func TestKubeNotTheNode(t *testing.T) {
	for body, is := range map[string]bool{
		`{"kind":"Node","metadata":{"name":"k"}}`:   true,
		`{"kind":"Node","metadata":{"name":"K"}}`:   true,
		`{"kind":"Node","metadata":{"name":"q"}}`:   false,
		`{"kind":"Status","metadata":{"name":"k"}}`: false,
		`<html>`: false,
	} {
		if why := kubeNotTheNode("K", []byte(body)); (why == "") != is {
			t.Errorf("asked for K, %s: said %q, want it taken: %v", body, why, is)
		}
	}
}
