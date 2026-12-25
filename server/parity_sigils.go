package server

import (
	"context"
	"net/http"
	"strings"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/parity"
	"github.com/teranos/QNTX/server/sigil"
)

// "parity the sigil is what an Agent should deal with through MCP."
//
// "A way to keep Agents honest, of course": what a signum declares it follows,
// held to the reference as the node pins it.

// everySignumFollows is what every signum follows by its shape alone, declared
// once and not signum by signum: "On the Agent Card a signum is described as
// an AgentSkill" (sigil.proto),
// and to MCP "a tool is one sigil" (mcp.go).
func everySignumFollows() []*protocol.Follows {
	return []*protocol.Follows{
		{Reference: "a2a", Columns: []*protocol.Corresponds{
			// "there cant be two signa of the same name"
			{Field: "protocol.Signum.name", Column: "AgentSkill.id"},
			{Field: "protocol.Signum.name", Column: "AgentSkill.name"},
			{Field: "protocol.Signum.description", Column: "AgentSkill.description"},
			{Field: "protocol.Signum.tags", Column: "AgentSkill.tags"},
		}},
		{Reference: "mcp", Columns: []*protocol.Corresponds{
			{Field: "protocol.Signum.name", Column: "Tool.name"},
			{Field: "protocol.Sigil.name", Column: "Tool.name"},
			{Field: "protocol.Signum.name", Column: "Tool.title"},
			{Field: "protocol.Sigil.name", Column: "Tool.title"},
			{Field: "protocol.Sigil.does", Column: "Tool.description"},
			{Field: "protocol.Sigil.http", Column: "Tool.annotations"},
		}, Folds: []*protocol.Fold{
			// A property per param and per field, by its name (signa.go).
			{Field: "protocol.Sigil.takes", Column: "Tool.inputSchema", Key: "name"},
			{Field: "protocol.Sigil.gives", Column: "Tool.outputSchema", Key: "name"},
		}},
	}
}

func (s *QNTXServer) paritySignum() sigil.Signum {
	return sigil.Signum{
		Signum: &protocol.Signum{
			Name:        "parity",
			Description: governance.Say("parity"),
			Tags:        []string{"parity", "spec", "storage"},
			Sigils: []*protocol.Sigil{
				{
					Name: "hold",
					Does: governance.Say("parity-hold"),
					Takes: []*protocol.Param{
						{Name: "signum", Required: true, Says: governance.Say("parity-hold-signum")},
						{Name: "sigil", Says: governance.Say("parity-hold-sigil")},
						{Name: "reference", Says: governance.Say("parity-hold-reference")},
					},
					Gives: []*protocol.Field{
						{Name: "signum", Says: governance.Say("parity-hold-signum-2")},
						{Name: "sigil", Says: governance.Say("parity-hold-sigil-2")},
						{Name: "reference", Says: governance.Say("parity-hold-reference-2")},
						{Name: "clades", Says: governance.Say("parity-hold-clades")},
						{Name: "unfollowed", Says: governance.Say("parity-hold-unfollowed")},
						{Name: "missing", Says: governance.Say("parity-hold-missing")},
						{Name: "required", Says: governance.Say("parity-hold-required")},
						{Name: "ours", Says: governance.Say("parity-hold-ours")},
					},
					Http: &protocol.Endpoint{Method: http.MethodGet, Path: "/api/parity/hold"},
				},
				{
					Name:   "storage",
					Does:   governance.Say("parity-storage"),
					Answer: "protocol.ParityStorage",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: "/api/parity/storage"},
				},
				{
					Name:   "follows",
					Does:   governance.Say("parity-follows"),
					Answer: "protocol.ParityFollowed",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: "/api/parity/follows"},
				},
			},
		},
		Answers: map[string]sigil.Answer{"hold": s.parityHold, "storage": s.parityStorage, "follows": s.parityFollows},
	}
}

func (s *QNTXServer) parityHold(_ context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	var held *protocol.Signum
	var names []string
	for _, declared := range s.signa() {
		names = append(names, declared.GetName())
		if declared.GetName() != sent["signum"] {
			continue
		}
		// Held as it is served: what a sigil naming its answer gives is that
		// message's fields, and the messages they carry are in scope.
		signum, err := answeredOf(declared)
		if err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
		}
		held = signum.Signum
	}
	if held == nil {
		return nil, &protocol.Refusal{Why: sigil.NotFound, Param: "signum",
			Says: governance.Say("no-signum-the-node-holds", "sent", sent["signum"], "names", strings.Join(names, ", "))}
	}

	reference := sent["reference"]
	if reference == "" {
		var followed []string
		for _, f := range held.GetFollows() {
			followed = append(followed, f.GetReference())
		}
		switch len(followed) {
		case 0:
			return nil, &protocol.Refusal{Why: sigil.NotFound, Param: "signum",
				Says: governance.Say("follows-nothing-of-its-own-a2a-and", "held", held.GetName())}
		case 1:
			reference = followed[0]
		default:
			return nil, &protocol.Refusal{Why: sigil.Missing, Param: "reference",
				Says: governance.Say("follows-so-the-reference-is-to-be", "held", held.GetName(), "followed", strings.Join(followed, ", "))}
		}
	}

	schema, refused := parity.Reference(reference)
	if refused != nil {
		return nil, refused
	}
	declared := &protocol.Signum{Name: held.GetName(), Sigils: held.GetSigils(),
		Follows: byReference(append(append([]*protocol.Follows{}, held.GetFollows()...), everySignumFollows()...))}
	p, refused := parity.Hold(declared, sent["sigil"], reference, schema)
	if refused != nil {
		return nil, refused
	}
	return p, nil
}

// byReference is one Follows per reference: what a signum declares of a
// reference and what every signum follows of it by its shape are held together.
func byReference(follows []*protocol.Follows) []*protocol.Follows {
	var merged []*protocol.Follows
	at := map[string]*protocol.Follows{}
	for _, f := range follows {
		held, ok := at[f.GetReference()]
		if !ok {
			held = &protocol.Follows{Reference: f.GetReference()}
			at[f.GetReference()] = held
			merged = append(merged, held)
		}
		held.Columns = append(held.Columns, f.GetColumns()...)
		held.Folds = append(held.Folds, f.GetFolds()...)
	}
	return merged
}

// parityFollows is what the parity window offers to hold: every signum, with
// what it declares it follows and what every signum follows by its shape.
func (s *QNTXServer) parityFollows(context.Context, sigil.Sent) (any, *protocol.Refusal) {
	var byShape []string
	for _, f := range everySignumFollows() {
		byShape = append(byShape, f.GetReference())
	}
	answer := &protocol.ParityFollowed{}
	for _, signum := range s.signa() {
		followed := &protocol.SignumFollowed{Signum: signum.GetName(), ByShape: byShape}
		for _, f := range signum.GetFollows() {
			followed.Declares = append(followed.Declares, f.GetReference())
		}
		answer.Signa = append(answer.Signa, followed)
	}
	return answer, nil
}

func (s *QNTXServer) parityStorage(context.Context, sigil.Sent) (any, *protocol.Refusal) {
	things, err := parity.Storage()
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	answer := &protocol.ParityStorage{Describes: "source", Things: make([]*protocol.StoredThing, 0, len(things))}
	for _, t := range things {
		answer.Things = append(answer.Things, &protocol.StoredThing{Name: t.Name, Sqlite: t.SQLite, Duckdb: t.DuckDB, Postgres: t.Postgres, Rebuilt: t.Rebuilt, Sites: t.Sites})
	}
	return answer, nil
}
