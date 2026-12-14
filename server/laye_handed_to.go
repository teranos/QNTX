package server

import (
	"context"
	"encoding/json"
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
	mu     sync.Mutex
	origin string
	did    string
	at     time.Time
}

var theLayeKey layeKey

// 「[Fable 5.2] layeHandedTo is the did:key of the laye this node hands to, as that laye」
// 「[Fable 5.2] says it at its origin, over HTTPS or on this machine alone.」
func (s *QNTXServer) layeHandedTo(ctx context.Context) (string, error) {
	origin := s.layeOrigin()
	if origin == "" {
		return "", errors.New("am.toml names no [laye] origin")
	}
	if refused := layeReachable(origin); refused != nil {
		return "", refused
	}
	theLayeKey.mu.Lock()
	defer theLayeKey.mu.Unlock()
	if theLayeKey.origin == origin && theLayeKey.did != "" && time.Since(theLayeKey.at) < layeKeyHeld {
		return theLayeKey.did, nil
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
	theLayeKey.origin, theLayeKey.did, theLayeKey.at = origin, doc.ID, time.Now()
	return doc.ID, nil
}
