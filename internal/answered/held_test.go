package answered

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	errors "github.com/teranos/sacred-error"
)

func TestAHoldCarriesTheErrorOut(t *testing.T) {
	ctx, held := WithHeld(context.Background())
	_, any := held.Made()
	assert.False(t, any, "nothing answered no yet")

	made := With("here", errors.WithDetail(errors.New("K did not answer"), "dial tcp: connection refused"), http.StatusBadGateway)
	require.True(t, Hold(ctx, made))

	got, any := held.Made()
	require.True(t, any)
	assert.Equal(t, made.ID(), got.ID())
	assert.Equal(t, "K did not answer", got.Title())
	assert.Contains(t, got.Why(), "connection refused")
}

func TestTheFirstAnswerIsTheOneHeld(t *testing.T) {
	ctx, held := WithHeld(context.Background())
	first := With("here", errors.New("first"), http.StatusForbidden)
	Hold(ctx, first)
	Hold(ctx, With("here", errors.New("second"), http.StatusConflict))
	got, _ := held.Made()
	assert.Equal(t, first.ID(), got.ID())
}

func TestNoHoldOpenIsSaid(t *testing.T) {
	assert.False(t, Hold(context.Background(), With("here", errors.New("no"), http.StatusNotFound)))
	var none *Held
	_, any := none.Made()
	assert.False(t, any)
}
