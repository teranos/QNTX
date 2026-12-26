package server

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/teranos/QNTX/server/sigil"
	errors "github.com/teranos/sacred-error"
)

// "and why not have something like dq {node} {project} {PR} in order to have it talk to Mycelia or etcd or however we want to make the deployment available universally across the cluster"
// "so, think about how it can fail as well"
//
// 「[Opus 5.5] etcd, as the node sees it, and the machine's mycelia behind it: given an ask, it
// 「[Opus 5.5] writes what came of it under /deployed/ with the asking's id, after a while.」」
type deployEtcd struct {
	mu   sync.Mutex
	held map[string]string
	put  []string
	// 「[Opus 5.6] How long the last ask was said to stay.」
	goesAfter time.Duration
	putErr    error
	readErr   error
	closed    int
	// 「[Opus 5.5] What mycelia does with an ask: nil takes nothing.」
	mycelia func(key, value string) (done bool, said string)
	after   time.Duration
}

func (d *deployEtcd) Put(key, value string, goesAfter time.Duration) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.putErr != nil {
		return d.putErr
	}
	d.put = append(d.put, key+"="+value)
	d.goesAfter = goesAfter
	d.held[key] = value
	if d.mycelia != nil {
		go func() {
			time.Sleep(d.after)
			done, said := d.mycelia(key, value)
			asked, id, _ := strings.Cut(value, " ")
			came, _ := json.Marshal(deployOutcome{ID: id, Asked: asked, Done: done, Said: said, At: "2026-12-13 20:00Z", Machine: "T"})
			d.mu.Lock()
			delete(d.held, key)
			d.held["/deployed/"+strings.TrimPrefix(key, "/deploy/")] = string(came)
			d.mu.Unlock()
		}()
	}
	return nil
}

func (d *deployEtcd) Read(key string) (string, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.readErr != nil {
		return "", false, d.readErr
	}
	v, ok := d.held[key]
	return v, ok, nil
}

func (d *deployEtcd) Close() { d.closed++ }

func askingDeploys(t *testing.T, d *deployEtcd, waits time.Duration) *QNTXServer {
	t.Helper()
	was, wasWaits, wasEvery := deployKeysOf, deployWaits, deployReadsEvery
	deployKeysOf = func(*QNTXServer) (deployKeeper, error) { return d, nil }
	deployWaits, deployReadsEvery = waits, 10*time.Millisecond
	t.Cleanup(func() { deployKeysOf, deployWaits, deployReadsEvery = was, wasWaits, wasEvery })
	return &QNTXServer{logger: zap.NewNop().Sugar()}
}

func TestADeployIsAskedInEtcdAndWhatCameOfItIsSaid(t *testing.T) {
	d := &deployEtcd{held: map[string]string{}, after: 30 * time.Millisecond,
		mycelia: func(key, value string) (bool, string) { return true, "teranos/QNTX as T follows pull request 2064" }}
	// 「[Opus 5.5] What an earlier asking came to is there before, under another id.」
	d.held["/deployed/T/teranos/QNTX"] = `{"id":"earlier","asked":"7","done":true,"said":"an earlier one","machine":"T"}`
	s := askingDeploys(t, d, 2*time.Second)

	got, refused := s.deploysAsk(context.Background(), sigil.Sent{"node": "T", "project": "teranos/QNTX", "pull": "2064"})
	if refused != nil {
		t.Fatalf("refused: %s", refused.Says)
	}
	answer := got.(map[string]any)
	if len(d.put) != 1 || !strings.HasPrefix(d.put[0], "/deploy/T/teranos/QNTX=2064 ") {
		t.Fatalf("etcd was asked to hold %v, and not /deploy/T/teranos/QNTX holding 2064 and an id", d.put)
	}
	id := strings.TrimPrefix(d.put[0], "/deploy/T/teranos/QNTX=2064 ")
	if answer["id"] != id || answer["taken"] != true || answer["done"] != true || answer["machine"] != "T" ||
		answer["said"] != "teranos/QNTX as T follows pull request 2064" {
		t.Fatalf("the answer is %v; it says what came of this asking, %s, and not the earlier one", answer, id)
	}
	if d.closed != 1 {
		t.Fatalf("etcd was closed %d times after the asking, and not once", d.closed)
	}
	// "if we want to keep things longer that is an intentional act, not something the system should decide to just linger on."
	if d.goesAfter != 24*time.Hour {
		t.Fatalf("the ask was put to stay %s, and not a day", d.goesAfter)
	}
}

func TestADeployMyceliaRefusesIsSaidAsNotDone(t *testing.T) {
	d := &deployEtcd{held: map[string]string{},
		mycelia: func(key, value string) (bool, string) {
			return false, "Ground-Institute/laye runs on this machine as layedev, T, and none of them is K"
		}}
	s := askingDeploys(t, d, 2*time.Second)
	got, refused := s.deploysAsk(context.Background(), sigil.Sent{"node": "K", "project": "Ground-Institute/laye", "pull": "5"})
	if refused != nil {
		t.Fatalf("refused: %s", refused.Says)
	}
	answer := got.(map[string]any)
	if answer["taken"] != true || answer["done"] != false || !strings.Contains(answer["said"].(string), "none of them is K") {
		t.Fatalf("the answer is %v; it says mycelia took it and did not do it, and why", answer)
	}
}

func TestADeployNobodyTakesIsSaidToStayAsked(t *testing.T) {
	d := &deployEtcd{held: map[string]string{}}
	s := askingDeploys(t, d, 100*time.Millisecond)
	got, refused := s.deploysAsk(context.Background(), sigil.Sent{"node": "T", "project": "teranos/QNTX", "pull": "main"})
	if refused != nil {
		t.Fatalf("refused: %s", refused.Says)
	}
	answer := got.(map[string]any)
	if answer["taken"] != false || !strings.Contains(answer["said"].(string), "the ask stays in etcd") {
		t.Fatalf("the answer is %v; it says T did not take it, and that the ask stays", answer)
	}
	if _, there := d.held["/deploy/T/teranos/QNTX"]; !there {
		t.Fatalf("the ask is not in etcd any more")
	}
}

func TestADeployWhoseAskerGoesStaysAsked(t *testing.T) {
	d := &deployEtcd{held: map[string]string{}}
	s := askingDeploys(t, d, 10*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	got, refused := s.deploysAsk(ctx, sigil.Sent{"node": "T", "project": "teranos/QNTX", "pull": "1"})
	if refused != nil {
		t.Fatalf("refused: %s", refused.Says)
	}
	if answer := got.(map[string]any); answer["taken"] != false || !strings.Contains(answer["said"].(string), "the asker went") {
		t.Fatalf("the answer is %v", answer)
	}
}

func TestADeployEtcdDidNotReadIsSaidWithWhy(t *testing.T) {
	d := &deployEtcd{held: map[string]string{}, readErr: errors.New("etcdserver: permission denied")}
	s := askingDeploys(t, d, 50*time.Millisecond)
	got, _ := s.deploysAsk(context.Background(), sigil.Sent{"node": "T", "project": "teranos/QNTX", "pull": "1"})
	if said := got.(map[string]any)["said"].(string); !strings.Contains(said, "permission denied") {
		t.Fatalf("said %q, and not why what came of it was not read", said)
	}
}

func TestADeployEtcdDidNotTakeIsRefused(t *testing.T) {
	d := &deployEtcd{held: map[string]string{}, putErr: errors.New("etcdserver: permission denied")}
	s := askingDeploys(t, d, time.Second)
	_, refused := s.deploysAsk(context.Background(), sigil.Sent{"node": "T", "project": "teranos/QNTX", "pull": "1"})
	if refused == nil || refused.Why != sigil.Failed || !strings.Contains(refused.Says, "permission denied") {
		t.Fatalf("refused %+v, and not as failed with etcd's words", refused)
	}
}

func TestADeployThatNamesNothingIsRefusedBeforeEtcdIsAsked(t *testing.T) {
	long := strings.Repeat("a", 101)
	for _, c := range []struct{ node, project, pull, param string }{
		{"", "teranos/QNTX", "1", "node"},
		{"a/b", "teranos/QNTX", "1", "node"},
		{".T", "teranos/QNTX", "1", "node"},
		{"T", "teranos", "1", "project"},
		{"T", "teranos/QNTX/more", "1", "project"},
		{"T", long + "/QNTX", "1", "project"},
		{"T", "teranos/QNTX", "0", "pull"},
		{"T", "teranos/QNTX", "07", "pull"},
		{"T", "teranos/QNTX", "1234567890", "pull"},
		{"T", "teranos/QNTX", "newest", "pull"},
	} {
		d := &deployEtcd{held: map[string]string{}}
		s := askingDeploys(t, d, time.Second)
		_, refused := s.deploysAsk(context.Background(), sigil.Sent{"node": c.node, "project": c.project, "pull": c.pull})
		if refused == nil || refused.Why != sigil.Invalid || refused.Param != c.param {
			t.Errorf("%q %q %q: refused %+v, and not for %s", c.node, c.project, c.pull, refused, c.param)
		}
		if len(d.put) != 0 {
			t.Errorf("%q %q %q: etcd was asked to hold %v", c.node, c.project, c.pull, d.put)
		}
	}
}
