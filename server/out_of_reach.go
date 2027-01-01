package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/reach"
	errors "github.com/teranos/sacred-error"
)

// "SESSION CANT REACH, IT NEEDS REACH LINE(S), IT GETS IN FRONT OF MY VIA AG OR LIVE ACTIVITY AS SOMETHING TO APPROVE,"
// "EASILY AND FAST"
// "AND WITHOUT CHANCE FOR USER ERROR"
// "CAN WE PLEASE STOP EXPECTING AN AGENT TO REQUEST IT OWN PERMISSIONS AND ALSO BE PERFECT?"
//
// A request refused for reach puts the reach it lacked into the approval
// pack of the person it stands for, at laye: the line, made from the
// refusal itself, this node, and who was refused. Approved there, the line
// is written here as that person.

// reachLackedPath is where laye takes the reach a refusal lacked (laye-front REACH_LACKED).
const reachLackedPath = "/laye/pack/reach"

// reachLacked is what laye is handed of one refusal.
type reachLacked struct {
	NodeDID string `json:"node_did"`
	// Node is what the node is called, its host's name, so the item says it and not its key.
	Node     string `json:"node"`
	Path     string `json:"path"`
	To       string `json:"to"`
	AskerDID string `json:"asker_did"`
	Asker    string `json:"asker"`
	Person   string `json:"person"`
}

// tellLayeOutOfReach hands laye the reach a refused request lacked. It never
// holds up the refusal, and what could not be handed is said in the log.
//
// "i know what i am agreeing to"
// 「[Opus 5.6] On 2026-12-23 the person said yes twice to http:github:runs on k, and k refused」
// 「[Opus 5.6] both: no line written at runtime opens the node's own route. What a yes does not」
// 「[Opus 5.6] open is not asked of them, by the check that would refuse it, and who was refused」
// 「[Opus 5.6] is told where it does open.」
func (s *QNTXServer) tellLayeOutOfReach(admitted auth.Admission, route string) string {
	if route == "" {
		return ""
	}
	lacked := reach.Line{Paths: []string{route}, Roles: []string{admitted.LevelName()}}
	if len(lacked.Unopenable(s.pluginRoute)) > 0 {
		s.logger.Infow("The reach a refused request lacked opens in the Tablet of Reach alone, so no person is asked for it",
			"route", route, "level", admitted.LevelName())
		return route + " opens to " + admitted.LevelName() + " in the Tablet of Reach this node is built with, and by no yes in ag"
	}
	s.handLayeTheReach(admitted, route)
	return ""
}

// 「[Opus 5.6] handLayeTheReach puts a reach a yes does open before the person.」
func (s *QNTXServer) handLayeTheReach(admitted auth.Admission, route string) {
	if admitted.Identity == "" {
		return
	}
	asker, label := admitted.TokenDID, admitted.TokenLabel
	if admitted.Grant != nil {
		asker, label = admitted.Grant.DID, admitted.Grant.Label
	}
	if asker == "" {
		asker = admitted.Identity
	}
	if label == "" {
		label = admitted.DisplayName
	}
	if s.authHandler == nil {
		return
	}
	own, err := s.authHandler.OwnDID()
	if err != nil {
		s.logger.Errorw("The reach a refused request lacked was not put before its person", "route", route, "error", err)
		return
	}
	host, err := os.Hostname()
	if err != nil {
		host = ""
	}
	lacked := reachLacked{NodeDID: own, Node: host, Path: route, To: admitted.LevelName(), AskerDID: asker, Asker: label, Person: admitted.Identity}
	go func() {
		if err := s.handLaye(context.Background(), reachLackedPath, lacked); err != nil {
			s.logger.Errorw("The reach a refused request lacked was not put before its person",
				"route", route, "level", lacked.To, "asker", asker, "error", err)
			return
		}
		s.logger.Infow("The reach a refused request lacked waits on its person at laye",
			"route", route, "level", lacked.To, "asker", asker, "person", admitted.Identity)
	}()
}

// handLaye posts what to laye's path, signed as this node.
func (s *QNTXServer) handLaye(ctx context.Context, path string, what any) error {
	return s.handLayeAt(ctx, s.layeOrigin(), path, what)
}

// 「[Opus 5.6] handLayeAt posts what to path at the laye that answers at origin, signed as this node.」
func (s *QNTXServer) handLayeAt(ctx context.Context, origin, path string, what any) error {
	if origin == "" {
		return errors.New("am.toml names no [laye] origin")
	}
	if s.authHandler == nil {
		return errors.New("this node has no key to sign as")
	}
	signed, err := s.authHandler.SignedAsNode(origin)
	if err != nil {
		return err
	}
	body, err := json.Marshal(what)
	if err != nil {
		return errors.Wrap(err, "what laye is handed did not serialize")
	}
	within, done := context.WithTimeout(ctx, handedWithin)
	defer done()
	req, err := http.NewRequestWithContext(within, http.MethodPost, origin+path, bytes.NewReader(body))
	if err != nil {
		return errors.Wrap(err, "the request to laye was not made")
	}
	req.Header.Set("Authorization", signed)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return errors.Wrapf(err, "laye at %s did not answer", origin)
	}
	defer resp.Body.Close()
	said, err := io.ReadAll(io.LimitReader(resp.Body, 1<<14))
	if err != nil {
		return errors.Wrap(err, "laye's answer did not arrive")
	}
	if resp.StatusCode != http.StatusOK {
		return errors.Newf("laye answered %d: %s", resp.StatusCode, strings.TrimSpace(string(said)))
	}
	return nil
}
