package server

import (
	"context"
	"os"
	"time"
)

// "CAN WE PLEASE STOP EXPECTING AN AGENT TO REQUEST IT OWN PERMISSIONS AND ALSO BE PERFECT?"
// "yeah, it jus tfeels like this should happen for sure"
//
// A key that signed as itself for this node, that the node holds nothing
// for, is put in the approval pack of each of the node's ROOT, at laye: admit
// it. Approved there, the primary carries the person to this node's
// /auth/admit.

// keyUnknownPath is where laye takes a key to admit (laye-front KEY_UNKNOWN).
const keyUnknownPath = "/laye/pack/admit"

// keyUnknown is what laye is handed of one key.
type keyUnknown struct {
	NodeDID string `json:"node_did"`
	// 「[Fable 5.2] Node is what the node is called, so the item says it and not its key.」
	Node   string `json:"node"`
	DID    string `json:"did"`
	Label  string `json:"label"`
	Person string `json:"person"`
}

// tellLayeUnknownKey hands laye a key this node holds nothing for, once for
// each ROOT. It never holds up the refusal, and what could not be handed is
// said in the log.
func (s *QNTXServer) tellLayeUnknownKey(did, label string) {
	if s.authHandler == nil {
		return
	}
	label = s.present.calledUnknown(did, label, time.Now())
	own, err := s.authHandler.OwnDID()
	if err != nil {
		s.logger.Errorw("A key this node holds nothing for was not put before its ROOT", "did", did, "error", err)
		return
	}
	// 「[Fable 5.2] The node goes by its own name ([node] name); only a node with none goes by its host's.」
	name := s.deps.cfg.Node.Name
	if name == "" {
		if host, err := os.Hostname(); err == nil {
			name = host
		}
	}
	for _, person := range s.authHandler.Roots() {
		unknown := keyUnknown{NodeDID: own, Node: name, DID: did, Label: label, Person: person}
		go func() {
			if err := s.handLaye(context.Background(), keyUnknownPath, unknown); err != nil {
				s.logger.Errorw("A key this node holds nothing for was not put before its ROOT",
					"did", did, "label", label, "person", person, "error", err)
				return
			}
			s.logger.Infow("A key this node holds nothing for waits on its ROOT at laye",
				"did", did, "label", label, "person", person)
		}()
	}
}

// "A new machine should not need this by hand."
//
// 「[Fable 5.2] calledUnknown is the name a key that gave none is handed to laye by: the node it」
// 「[Fable 5.2] is present as. laye puts no key before a person without a name (laye-front asked_by).」
// 「[Fable 5.2] T's node asked q for a runner on 2026-12-23 11:26:41 UTC, its key by its did alone:」
// 「[Fable 5.2] laye answered 422 for each ROOT, and nothing waited for anyone.」
func (p *presentDIDs) calledUnknown(did, label string, now time.Time) string {
	if label != "" {
		return label
	}
	if node, present := p.nodeOf(did, now); present {
		return "node " + node
	}
	return ""
}
