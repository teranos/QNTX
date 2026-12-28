package usage

import (
	"net/http"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/teranos/QNTX/ats/types"
	qntxtest "github.com/teranos/QNTX/internal/testing"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] onANode is usage on a node that has a database and an identity, and what has says besides.」
func onANode(t *testing.T, has func(*Node)) *Usage {
	t.Helper()
	node := Node{
		Context: t.Context(), Logger: zap.NewNop().Sugar(), DB: qntxtest.CreateTestDB(t),
		IdentityToken: func(audience string) (string, error) { return "the node, to " + audience, nil },
		DID:           func() string { return "did:key:the-node" },
		Method: func(w http.ResponseWriter, r *http.Request, method string) bool {
			if r.Method != method {
				w.WriteHeader(http.StatusMethodNotAllowed)
			}
			return r.Method == method
		},
		Failed: func(w http.ResponseWriter, err error, context string, status int) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(context + ": " + err.Error()))
		},
		Whole: func(w http.ResponseWriter, status int, failure errors.Error) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(failure.Title() + ": " + failure.Why()))
		},
	}
	if has != nil {
		has(&node)
	}
	return New(node)
}

func reading(id, window, session string, at time.Time, used float64) *types.As {
	return &types.As{
		ID: id, Subjects: []string{window}, Predicates: []string{ReadingPredicate}, Contexts: []string{"session:" + session},
		Actors: []string{"did:key:alice", ReadingActor}, Timestamp: at, CreatedAt: at,
		Attributes: map[string]any{"used_percentage": used, "resets_at": float64(1791079800)},
	}
}
