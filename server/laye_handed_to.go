package server

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/teranos/QNTX/server/auth"
	errors "github.com/teranos/sacred-error"
)

// "if i cant approve it, it should 1. not release by itself 2. get us in a state where i can approve or deny it"
// "no, laye should be the only way"
//
// 「[Fable 5.2] A node with no laye in front of it hands what is said to its agent to the」
// 「[Fable 5.2] laye am.toml names ([laye] origin), and takes back what that laye released.」
// 「[Fable 5.2] Whose signature that is, the laye says itself, at its own origin」
// 「[Fable 5.2] (ADR-061: `/.well-known/did.json` holds the key alone).」

// 「[Fable 5.2] layeKeyPath is where a laye says its own key.」
const layeKeyPath = "/.well-known/did.json"

// 「[Fable 5.2] layeKeyHeld is how long the key a laye said is held before it is asked again.」
const layeKeyHeld = 5 * time.Minute

type layeKey struct {
	did string
	at  time.Time
}

// 「[Opus 5.6] theLayeKeys is the key each laye said, by where it answers.」
var theLayeKeys struct {
	mu   sync.Mutex
	said map[string]layeKey
}

// 「[Opus 5.6] layesKeys is the did:key of each laye this node hands to. One that does not say its key is why, and」
// 「[Opus 5.6] the others are still known.」
func (s *QNTXServer) layesKeys(ctx context.Context) ([]string, error) {
	var keys []string
	var not error
	for _, origin := range s.layesHandedTo() {
		did, err := s.layeSaysItsKey(ctx, origin)
		if err != nil {
			not = stderrors.Join(not, err)
			continue
		}
		keys = append(keys, did)
	}
	return keys, not
}

// 「[Fable 5.2] layeSaysItsKey is the did:key of a laye this node hands to, as that laye」
// 「[Fable 5.2] says it at its origin, over HTTPS or on this machine alone.」
func (s *QNTXServer) layeSaysItsKey(ctx context.Context, origin string) (string, error) {
	if origin == "" {
		return "", errors.New("am.toml names no [laye] origin")
	}
	if refused := layeReachable(origin); refused != nil {
		return "", refused
	}
	theLayeKeys.mu.Lock()
	defer theLayeKeys.mu.Unlock()
	if held, ok := theLayeKeys.said[origin]; ok && time.Since(held.at) < layeKeyHeld {
		return held.did, nil
	}
	within, done := context.WithTimeout(ctx, handedWithin)
	defer done()
	req, err := http.NewRequestWithContext(within, http.MethodGet, origin+layeKeyPath, nil)
	if err != nil {
		return "", errors.Wrap(err, "the ask for laye's key was not made")
	}
	resp, err := toLaye.Do(req)
	if err != nil {
		return "", errors.Wrapf(err, "laye at %s did not say its key", origin)
	}
	defer resp.Body.Close()
	said, err := io.ReadAll(io.LimitReader(resp.Body, 1<<14))
	if err != nil {
		return "", errors.Wrapf(err, "laye's key at %s did not arrive", origin)
	}
	if resp.StatusCode != http.StatusOK {
		return "", errors.Newf("laye at %s answered %d to %s", origin, resp.StatusCode, layeKeyPath)
	}
	var doc struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(said, &doc); err != nil {
		return "", errors.Wrapf(err, "what laye at %s says at %s does not read", origin, layeKeyPath)
	}
	if _, err := auth.DecodeUserDID(doc.ID); err != nil {
		return "", errors.Wrapf(err, "laye at %s says %q, which is no did:key", origin, doc.ID)
	}
	if theLayeKeys.said == nil {
		theLayeKeys.said = map[string]layeKey{}
	}
	theLayeKeys.said[origin] = layeKey{did: doc.ID, at: time.Now()}
	return doc.ID, nil
}
