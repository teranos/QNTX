package answered

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	errors "github.com/teranos/sacred-error"
)

func helper(status int) errors.Error {
	return With("here", errors.New("no"), status, "helper", "outer")
}
func outer(status int) errors.Error { return helper(status) }

func TestTheLocationIsThePlaceThatSaidNo(t *testing.T) {
	first := outer(http.StatusForbidden)
	second := helper(http.StatusForbidden)
	assert.Contains(t, first.Location(), "TestTheLocationIsThePlaceThatSaidNo:")
	assert.Contains(t, second.Location(), "TestTheLocationIsThePlaceThatSaidNo:")
	assert.NotEqual(t, first.Location(), second.Location())
}

func TestTheStatusSaysHowBadItIs(t *testing.T) {
	assert.Equal(t, errors.Warn, helper(http.StatusForbidden).Severity())
	assert.Equal(t, errors.Err, helper(http.StatusInternalServerError).Severity())
}

func TestTheBodyIsTheErrorAndTheSentenceBesideIt(t *testing.T) {
	made := With("here", errors.New("no"), http.StatusConflict)
	body, err := Body(made, "no")
	require.NoError(t, err)
	var said map[string]any
	require.NoError(t, json.Unmarshal(body, &said))
	assert.Equal(t, "no", said["error"])
	var read errors.Error
	require.NoError(t, json.Unmarshal(body, &read))
	assert.Equal(t, made.ID(), read.ID())
	assert.Equal(t, made.Location(), read.Location())
}

func TestAnAnswerThatSaysNothingIsStillAnError(t *testing.T) {
	assert.Equal(t, "Conflict", With("here", errors.New(""), http.StatusConflict).Title())
}

// "we own errors, not sentry"
func TestEveryErrorIsHandedToTheKeeper(t *testing.T) {
	var kept []string
	KeepWith(func(made errors.Error, where string) { kept = append(kept, where) })
	defer KeepWith(nil)
	outer(http.StatusForbidden)
	require.Len(t, kept, 1)
	assert.Contains(t, kept[0], "TestEveryErrorIsHandedToTheKeeper:")

	KeepWith(nil)
	outer(http.StatusForbidden)
	assert.Len(t, kept, 1, "nothing is kept after the keeper stops")
}
