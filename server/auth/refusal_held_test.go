package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/internal/answered"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// "for this logline we aren't really saying anything"
// 「[Opus 5.5] Where the request came through a hold, writeError hands it the Error and says no」
// 「[Opus 5.5] line of its own: the access line says it, with the request.」
func TestARefusalIsHandedToTheHoldAndNotSaidTwice(t *testing.T) {
	core, written := observer.New(zapcore.DebugLevel)
	h := &Handler{logger: zap.New(core).Sugar()}
	ctx, held := answered.WithHeld(httptest.NewRequest(http.MethodGet, "/n/K/api/files/", nil).Context())
	r := httptest.NewRequest(http.MethodGet, "/n/K/api/files/", nil).WithContext(ctx)

	h.writeError(httptest.NewRecorder(), r, http.StatusBadGateway, "K did not answer", shown{errors.New("dial tcp 10.88.0.2:8770: connect: connection refused")})

	made, any := held.Made()
	require.True(t, any, "the hold was handed nothing")
	assert.Equal(t, "K did not answer", made.Title())
	assert.Equal(t, "dial tcp 10.88.0.2:8770: connect: connection refused", made.Why())
	assert.Zero(t, written.Len(), "writeError said a line of its own beside the access line: %v", written.All())
}

// 「[Opus 5.5] With no hold open, the line says itself: what it said no with, and the request,」
// 「[Opus 5.5] which it now holds. Never "Login" when it was not one, and never its location.」
func TestARefusalNoHoldTookSaysItsOwnRequest(t *testing.T) {
	core, written := observer.New(zapcore.DebugLevel)
	h := &Handler{logger: zap.New(core).Sugar()}
	r := httptest.NewRequest(http.MethodPost, "/n/K/api/attestations", nil)

	h.writeError(httptest.NewRecorder(), r, http.StatusBadGateway, "K did not answer", shown{errors.New("context canceled")})

	require.Equal(t, 1, written.Len())
	line := written.All()[0]
	assert.Equal(t, "K did not answer", line.Message)
	said := line.ContextMap()
	assert.Equal(t, http.MethodPost, said["method"])
	assert.Equal(t, "/n/K/api/attestations", said["path"])
	assert.Equal(t, "context canceled", said["why"])
	assert.NotContains(t, said, "location")
}
