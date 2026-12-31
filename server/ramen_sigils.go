package server

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/reach"
	"github.com/teranos/QNTX/server/sigil"
)

// "Mycelia would be picking up eligible backlog items from etcd and putting it into ramen's backlog"
// "i would want most rituals to run through ramen"
// "while something like an RCAer has its own path"
//
// 「[Fable 5.2] An item waits in the cluster's etcd as the key /backlog/<kind>/<name>, its value the」
// 「[Fable 5.2] item on one line (Ground-Institute/mycelia backlog.d). The node places one for what is」
// 「[Fable 5.2] linked into it: a press of a pbt's play button is the first. Asked over the subsystem」
// 「[Fable 5.2] surface alone, where no caller crosses, so no line of reach is about it.」

const (
	// 「[Fable 5.2] placedPrefix is where an item waits for a machine's ramen, as mycelia reads it (its PREFIX).」
	placedPrefix = "/backlog/"
	// 「[Fable 5.2] ramenPath is the endpoint a sigil is, and no surface serves it.」
	ramenPath = "/api/ramen/place"
	// 「[Fable 5.2] kindBytes and itemNameBytes are the most a kind and an item's name hold, as ramen」
	// 「[Fable 5.2] names them (its bounds.d, kindNamed, and backlog.d, itemNamed).」
	kindBytes     = 64
	itemNameBytes = 200
)

// 「[Fable 5.2] placeKeeper puts value at key only where no key stands, to be let go by etcd after」
// 「[Fable 5.2] goesAfter, and says whether it put it.」
type placeKeeper interface {
	Place(key string, value []byte, goesAfter time.Duration) (bool, error)
	Close()
}

// 「[Fable 5.2] placeKeysOf is the node's etcd, as items are placed; a test hands its own.」
var placeKeysOf = func(s *QNTXServer) (placeKeeper, error) { return s.placeKeys() }

func (s *QNTXServer) ramenSignum() sigil.Signum {
	return sigil.Signum{
		Signum: &protocol.Signum{
			Name:        "ramen",
			Description: governance.Say("ramen"),
			Tags:        []string{"ramen", "mycelia", "etcd"},
			Sigils: []*protocol.Sigil{
				{
					Name: "place",
					// "and/or also evict if it's key value hasn't been changed since like three hours?"
					Does: governance.Say("ramen-place", "prefix", placedPrefix, "stays", backlogUnchangedFor.String()),
					Takes: []*protocol.Param{
						{Name: "kind", Required: true, Says: governance.Say("ramen-place-kind")},
						{Name: "name", Required: true, Says: governance.Say("ramen-place-name")},
						{Name: "item", Required: true, Says: governance.Say("ramen-place-item", "most", strconv.Itoa(backlogItemBytes))},
					},
					Gives: []*protocol.Field{
						{Name: "key", Says: governance.Say("ramen-place-key")},
						{Name: "stays", Says: governance.Say("ramen-place-stays")},
					},
					Http:     &protocol.Endpoint{Method: http.MethodPost, Path: ramenPath},
					Surfaces: []string{reach.OverSubsystem},
				},
			},
		},
		Answers: map[string]sigil.Answer{"place": s.ramenPlace},
	}
}

// 「[Fable 5.2] A kind of work, as mycelia and ramen name one: a-z, 0-9 and '-'.」
func kindOfWork(s string) bool {
	if s == "" || len(s) > kindBytes {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// 「[Fable 5.2] An item's name, a file's in ramen's backlog: a-z, 0-9, '-', '_' and '.', no dot first.」
func itemsName(s string) bool {
	if s == "" || len(s) > itemNameBytes || s[0] == '.' {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

func (s *QNTXServer) ramenPlace(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	kind, name, item := strings.TrimSpace(sent["kind"]), strings.TrimSpace(sent["name"]), strings.TrimSpace(sent["item"])
	if !kindOfWork(kind) {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "kind", Says: governance.Say("is-no-kind-of-work", "kind", strconv.Quote(kind), "most", strconv.Itoa(kindBytes))}
	}
	if !itemsName(name) {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "name", Says: governance.Say("is-no-items-name", "name", strconv.Quote(name), "most", strconv.Itoa(itemNameBytes))}
	}
	if lines := strings.Count(item, "\n") + 1; item == "" || lines > 1 || strings.Contains(item, "\r") || len(item) > backlogItemBytes {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "item", Says: governance.Say("is-not-an-item-on-one-line",
			"most", strconv.Itoa(backlogItemBytes), "bytes", strconv.Itoa(len(item)), "lines", strconv.Itoa(lines))}
	}
	keys, err := placeKeysOf(s)
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	defer keys.Close()
	key := placedPrefix + kind + "/" + name
	placed, err := keys.Place(key, []byte(item), backlogUnchangedFor)
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	if !placed {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "name", Says: governance.Say("stands-in-the-backlog-already", "key", key)}
	}
	s.logger.Infow("An item was placed in etcd for a machine's ramen", "key", key, "stays", backlogUnchangedFor.String())
	return map[string]any{"key": key, "stays": backlogUnchangedFor.String()}, nil
}
