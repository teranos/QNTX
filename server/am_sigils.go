package server

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/internal/version"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/sigil"
	"github.com/teranos/QNTX/server/syscap"
)

// Am is the node about itself (ADR-039): which build runs, what it can do, and
// what one item on the status line is doing. The status line itself answers
// text for a terminal as well as JSON, so it stays a route.

// amFollowsAgentCard is which of the node's own facts fill A2A's AgentCard,
// and nothing it does not have.
func amFollowsAgentCard() *protocol.Follows {
	return &protocol.Follows{Reference: "a2a", Columns: []*protocol.Corresponds{
		{Field: "protocol.Node.name", Column: "AgentCard.name"},
		{Field: "protocol.Node.description", Column: "AgentCard.description"},
		{Field: "protocol.VersionInfo.version", Column: "AgentCard.version"},
		{Field: "protocol.Node.signa", Column: "AgentCard.skills"},
		{Field: "protocol.Node.output_modes", Column: "AgentCard.default_output_modes"},
	}}
}

// amSignumName is am: being, the node, and the Agent Card that describes it.
const amSignumName = "am"

func (s *QNTXServer) amSignum() sigil.Signum {
	return sigil.Signum{
		Signum: &protocol.Signum{
			Name:    amSignumName,
			Follows: []*protocol.Follows{amFollowsAgentCard()},
			Sigils: []*protocol.Sigil{
				{
					Name:   "version",
					Does:   governance.Say("am-signum-name-version"),
					Answer: "protocol.VersionInfo",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: "/am/version"},
				},
				{
					// "am node same thing": am node answers the Agent Card the
					// asker would be given.
					Name: "node",
					Does: governance.Say("am-signum-name-node"),
					Gives: []*protocol.Field{
						{Name: "card", Says: governance.Say("am-signum-name-node-card"), Message: "lf.a2a.v1.AgentCard"},
					},
					Http: &protocol.Endpoint{Method: http.MethodGet, Path: "/am/node"},
				},
				amOASFSigil(),
				amRoomsSigils()[0],
				amRoomsSigils()[1],
				{
					Name:   "syscap",
					Does:   governance.Say("am-signum-name-syscap"),
					Answer: "protocol.SystemCapabilitiesMessage",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: "/am/syscap"},
				},
				{
					Name:  "item",
					Does:  governance.Say("am-signum-name-item"),
					Takes: []*protocol.Param{{Name: "name", Required: true, Says: governance.Say("am-signum-name-item-name")}},
					Gives: []*protocol.Field{{Name: "name", Says: governance.Say("am-signum-name-item-name-2")}},
					Http:  &protocol.Endpoint{Method: http.MethodGet, Path: "/am/statusline/{name}"},
				},
				{
					Name: "ground",
					Does: governance.Say("am-signum-name-ground"),
					Gives: []*protocol.Field{
						{Name: "started", Says: governance.Say("am-signum-name-ground-started")},
						{Name: "left", Says: governance.Say("am-signum-name-ground-left")},
						{Name: "watches", Says: governance.Say("am-signum-name-ground-watches")},
						{Name: "news", Says: governance.Say("am-signum-name-ground-news")},
						{Name: "failed", Says: governance.Say("am-signum-name-ground-failed")},
						{Name: "ug", Says: governance.Say("am-signum-name-ground-ug")},
						{Name: "comets", Says: governance.Say("am-signum-name-ground-comets")},
					},
					Http: &protocol.Endpoint{Method: http.MethodGet, Path: "/am/ground"},
				},
			},
		},
		Answers: map[string]sigil.Answer{
			"version": func(context.Context, sigil.Sent) (any, *protocol.Refusal) { return versionInfo(version.Get()), nil },
			"node":    s.amNode,
			"oasf":    s.amOASF,
			"syscap": func(context.Context, sigil.Sent) (any, *protocol.Refusal) {
				return capabilities(syscap.Get(s.store)), nil
			},
			"ground": s.amGround,
			"rooms":     s.amRooms,
			"rooms_set": s.amRoomsSet,
			"item": func(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
				return s.statusLineHandler.Item(ctx, sent["name"])
			},
		},
	}
}

// amNode is what am node answers: the card.
type amNode struct {
	Card json.RawMessage `json:"card"`
}

func (s *QNTXServer) amNode(ctx context.Context, _ sigil.Sent) (any, *protocol.Refusal) {
	caller := sigil.Caller(ctx)
	if caller == nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-card-names-where-its-caller-reached")}
	}
	body, err := cardJSON(s.a2aCard(caller).sdk())
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	return amNode{Card: body}, nil
}

// versionInfo is the build as am version answers it.
func versionInfo(v version.Info) *protocol.VersionInfo {
	return &protocol.VersionInfo{CommitHash: v.CommitHash, BuildTime: v.BuildTime, Version: v.Version, GoVersion: v.GoVersion, Platform: v.Platform}
}

// capabilities is what this build can do, as am syscap answers it.
func capabilities(m syscap.Message) *protocol.SystemCapabilitiesMessage {
	return &protocol.SystemCapabilitiesMessage{
		Type: m.Type, Store: m.Store,
		StorageBackend: m.StorageBackend, StorageOptimized: m.StorageOptimized, StorageVersion: m.StorageVersion,
		ParserBackend: m.ParserBackend, ParserOptimized: m.ParserOptimized, ParserVersion: m.ParserVersion, ParserSize: m.ParserSize,
	}
}
