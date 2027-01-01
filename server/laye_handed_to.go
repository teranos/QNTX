package server

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"io"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/teranos/QNTX/internal/sacred"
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

// 「[Opus 5.6] layeKeyNotSaid is how long a laye that did not say its key is not asked it again.」
const layeKeyNotSaid = 30 * time.Second

// 「[Opus 5.6] layeKey is what one laye said its key is, or why it did not. One asks it at a time.」
type layeKey struct {
	mu  sync.Mutex
	did string
	not error
	at  time.Time
}

// 「[Opus 5.6] theLayeKeys is the *layeKey of each laye, by where it answers.」
var theLayeKeys sync.Map

// 「[Opus 5.6] layesKeys is the did:key of each laye this node hands to, all asked at once. One that does not say its」
// 「[Opus 5.6] key is why, and the others are still known.」
func (s *QNTXServer) layesKeys(ctx context.Context) ([]string, error) {
	layes := s.layesHandedTo()
	said, nots := make([]string, len(layes)), make([]error, len(layes))
	var asking sync.WaitGroup
	for i, origin := range layes {
		sacred.GoTracked(&asking, "a laye asked its key", func() { said[i], nots[i] = s.layeSaysItsKey(ctx, origin) })
	}
	asking.Wait()
	return slices.DeleteFunc(said, func(did string) bool { return did == "" }), stderrors.Join(nots...)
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
	one, _ := theLayeKeys.LoadOrStore(origin, &layeKey{})
	held := one.(*layeKey)
	held.mu.Lock()
	defer held.mu.Unlock()
	if held.did != "" && time.Since(held.at) < layeKeyHeld {
		return held.did, nil
	}
	if held.not != nil && time.Since(held.at) < layeKeyNotSaid {
		return "", held.not
	}
	// 「[Opus 5.6] What it answers is for everyone who asks after, so who asked first going away does not end it.」
	held.did, held.not = askLayeItsKey(context.WithoutCancel(ctx), origin)
	held.at = time.Now()
	return held.did, held.not
}

// 「[Opus 5.6] askLayeItsKey asks the laye at origin its key.」
func askLayeItsKey(ctx context.Context, origin string) (string, error) {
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
	return doc.ID, nil
}
