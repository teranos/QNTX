package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/teranos/QNTX/server/reach"
	"github.com/teranos/QNTX/server/sigil"
	errors "github.com/teranos/sacred-error"
)

// "Mycelia would be picking up eligible backlog items from etcd and putting it into ramen's backlog"
//
// 「[Fable 5.2] etcd, as the node sees it when it places an item: a key that stands is not put again.」
type placeEtcd struct {
	held      map[string]string
	goesAfter time.Duration
	putErr    error
	asked     int
	closed    int
}

func (p *placeEtcd) Place(key string, value []byte, goesAfter time.Duration) (bool, error) {
	p.asked++
	if p.putErr != nil {
		return false, p.putErr
	}
	if _, stands := p.held[key]; stands {
		return false, nil
	}
	p.held[key] = string(value)
	p.goesAfter = goesAfter
	return true, nil
}

func (p *placeEtcd) Close() { p.closed++ }

func placingForRamen(t *testing.T, p *placeEtcd) *QNTXServer {
	t.Helper()
	was := placeKeysOf
	placeKeysOf = func(*QNTXServer) (placeKeeper, error) { return p, nil }
	t.Cleanup(func() { placeKeysOf = was })
	return &QNTXServer{logger: zap.NewNop().Sugar()}
}

func TestAnItemIsPlacedForRamenInEtcd(t *testing.T) {
	p := &placeEtcd{held: map[string]string{}}
	s := placingForRamen(t, p)

	got, refused := s.ramenPlace(context.Background(), sigil.Sent{"kind": "ritual", "name": "tidy-1798670000-4f2a", "item": "teranos/QNTX tidy\n"})
	if refused != nil {
		t.Fatalf("refused: %s", refused.Says)
	}
	const key = "/backlog/ritual/tidy-1798670000-4f2a"
	if held, there := p.held[key]; !there || held != "teranos/QNTX tidy" {
		t.Fatalf("etcd holds %v, and not the item on its one line at %s", p.held, key)
	}
	// "and/or also evict if it's key value hasn't been changed since like three hours?"
	if p.goesAfter != 3*time.Hour {
		t.Fatalf("the item was placed to wait %s, and not three hours", p.goesAfter)
	}
	answer := got.(map[string]any)
	if answer["key"] != key || answer["stays"] != "3h0m0s" {
		t.Fatalf("the answer is %v; it says the key the item waits at and how long", answer)
	}
	if p.closed != 1 {
		t.Fatalf("etcd was closed %d times after the placing, and not once", p.closed)
	}
}

func TestAnItemWhoseNameStandsIsNotPlacedAgain(t *testing.T) {
	const key = "/backlog/ritual/tidy-1798670000-4f2a"
	p := &placeEtcd{held: map[string]string{key: "teranos/QNTX tidy"}}
	s := placingForRamen(t, p)

	_, refused := s.ramenPlace(context.Background(), sigil.Sent{"kind": "ritual", "name": "tidy-1798670000-4f2a", "item": "another"})
	if refused == nil || refused.Why != sigil.Invalid || refused.Param != "name" || !strings.Contains(refused.Says, key) {
		t.Fatalf("the refusal is %v; it says the name stands, by its key", refused)
	}
	if p.held[key] != "teranos/QNTX tidy" {
		t.Fatalf("what stood at %s was written over: %q", key, p.held[key])
	}
}

func TestWhatIsNoKindNoNameOrNoLineIsRefusedBeforeEtcdIsAsked(t *testing.T) {
	for _, one := range []struct {
		sent  sigil.Sent
		param string
	}{
		{sigil.Sent{"kind": "Ritual", "name": "a", "item": "x"}, "kind"},
		{sigil.Sent{"kind": "rit/ual", "name": "a", "item": "x"}, "kind"},
		{sigil.Sent{"kind": strings.Repeat("k", 65), "name": "a", "item": "x"}, "kind"},
		{sigil.Sent{"kind": "ritual", "name": ".placing", "item": "x"}, "name"},
		{sigil.Sent{"kind": "ritual", "name": "a/b", "item": "x"}, "name"},
		{sigil.Sent{"kind": "ritual", "name": "Ideate", "item": "x"}, "name"},
		{sigil.Sent{"kind": "ritual", "name": strings.Repeat("n", 201), "item": "x"}, "name"},
		{sigil.Sent{"kind": "ritual", "name": "a", "item": "one\ntwo"}, "item"},
		{sigil.Sent{"kind": "ritual", "name": "a", "item": "  "}, "item"},
		{sigil.Sent{"kind": "ritual", "name": "a", "item": strings.Repeat("i", 1025)}, "item"},
	} {
		p := &placeEtcd{held: map[string]string{}}
		s := placingForRamen(t, p)
		_, refused := s.ramenPlace(context.Background(), one.sent)
		if refused == nil || refused.Why != sigil.Invalid || refused.Param != one.param || refused.Says == "" {
			t.Fatalf("%v was refused as %v, and not for its %s with why", one.sent, refused, one.param)
		}
		if p.asked != 0 {
			t.Fatalf("etcd was asked for %v, which is refused before it", one.sent)
		}
	}
}

func TestAnItemEtcdDidNotTakeIsSaidWithWhy(t *testing.T) {
	p := &placeEtcd{held: map[string]string{}, putErr: errors.New("etcdserver: permission denied")}
	s := placingForRamen(t, p)
	_, refused := s.ramenPlace(context.Background(), sigil.Sent{"kind": "ritual", "name": "a", "item": "x"})
	if refused == nil || refused.Why != sigil.Failed || !strings.Contains(refused.Says, "permission denied") {
		t.Fatalf("the refusal is %v; it says what etcd said", refused)
	}
	if p.closed != 1 {
		t.Fatalf("etcd was closed %d times after the placing, and not once", p.closed)
	}
}

func TestANodeWithNoEtcdSaysItPlacesNothing(t *testing.T) {
	was := placeKeysOf
	placeKeysOf = func(*QNTXServer) (placeKeeper, error) {
		return nil, errors.New("am.toml names no etcd, and an item is placed in the cluster's etcd")
	}
	t.Cleanup(func() { placeKeysOf = was })
	s := &QNTXServer{logger: zap.NewNop().Sugar()}
	_, refused := s.ramenPlace(context.Background(), sigil.Sent{"kind": "ritual", "name": "a", "item": "x"})
	if refused == nil || refused.Why != sigil.Failed || !strings.Contains(refused.Says, "names no etcd") {
		t.Fatalf("the refusal is %v; it says the node names no etcd", refused)
	}
}

// 「[Fable 5.2] What is linked into the node asks it, and no caller crosses: no line of reach is about it.」
func TestPlacingIsAskedOverTheSubsystemSurfaceAlone(t *testing.T) {
	s := &QNTXServer{logger: zap.NewNop().Sugar()}
	signum := s.ramenSignum()
	if err := signum.Check(); err != nil {
		t.Fatalf("the ramen signum does not say what it holds: %v", err)
	}
	place := signum.GetSigils()[0]
	if place.GetName() != "place" || !sigil.On(place, reach.OverSubsystem) {
		t.Fatalf("%s is not asked over the subsystem surface", place.GetName())
	}
	for _, surface := range []string{reach.OverHTTP, reach.OverMCP, reach.OverA2A, reach.OverPlugin} {
		if sigil.On(place, surface) {
			t.Fatalf("place is asked over %s, where a caller crosses", surface)
		}
	}
	if !strings.Contains(place.GetDoes(), "/backlog/") || !strings.Contains(place.GetDoes(), "3h0m0s") {
		t.Fatalf("place says %q, and not where an item waits and how long", place.GetDoes())
	}
}

// 「[Fable 5.2] What is linked into the node asks through the node's own host, as the play button's」
// 「[Fable 5.2] press does from the subsystem that takes it: the sigil is found among the node's own」
// 「[Fable 5.2] and answers there, and what it refuses comes back in its own words.」
func TestWhatIsLinkedIntoTheNodePlacesAnItemByAskingItsHost(t *testing.T) {
	p := &placeEtcd{held: map[string]string{}}
	was := placeKeysOf
	placeKeysOf = func(*QNTXServer) (placeKeeper, error) { return p, nil }
	t.Cleanup(func() { placeKeysOf = was })
	_, f := linkedServer(t)

	got, refused := f.host.Ask(context.Background(), "ramen", "place", map[string]any{"kind": "ritual", "name": "press-1798670000-4f2a9c01", "item": "tidy"})
	if refused != nil {
		t.Fatalf("refused, %s: %s", refused.GetWhy(), refused.GetSays())
	}
	if got == nil {
		t.Fatal("the host answered nothing of the item it placed")
	}
	const key = "/backlog/ritual/press-1798670000-4f2a9c01"
	if held, there := p.held[key]; !there || held != "tidy" {
		t.Fatalf("etcd holds %v, and not the item at %s", p.held, key)
	}

	_, refused = f.host.Ask(context.Background(), "ramen", "place", map[string]any{"kind": "ritual", "name": "press-1798670000-4f2a9c01", "item": "tidy"})
	if refused == nil || refused.GetWhy() != sigil.Invalid || refused.GetParam() != "name" {
		t.Fatalf("an item whose name stands was answered %v; it is refused by its name", refused)
	}

	placeKeysOf = was
	_, refused = f.host.Ask(context.Background(), "ramen", "place", map[string]any{"kind": "ritual", "name": "press-1798670001-00000000", "item": "tidy"})
	if refused == nil || refused.GetWhy() != sigil.Failed || refused.GetSays() == "" {
		t.Fatalf("a node that reaches no etcd answered %v; it says why it places nothing", refused)
	}
	t.Logf("a node that reaches no etcd says: %s", refused.GetSays())
}
