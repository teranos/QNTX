package server

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	errors "github.com/teranos/sacred-error"
)

// "Sentry takes at most 2K errors per month"
// 「[Opus 5.5] The lowest shade whose pace fits the month is the shade; past the month, nothing.」
func TestTheShadeIsTheLowestWhosePaceFitsTheMonth(t *testing.T) {
	assert.Equal(t, priorityPlugin, shadeOf(0, 2000, [4]int{100, 60, 30, 5}, 20).Shade, "everything fits")
	assert.Equal(t, priorityAgents, shadeOf(0, 2000, [4]int{150, 80, 40, 5}, 20).Shade, "plugins held back first")
	assert.Equal(t, priorityPeers, shadeOf(0, 2000, [4]int{150, 120, 40, 5}, 20).Shade, "then ramen, mycelia and ag")
	assert.Equal(t, priorityNode, shadeOf(0, 2000, [4]int{150, 120, 110, 5}, 20).Shade, "then only the node's own")
	assert.Equal(t, shadeNothing, shadeOf(1990, 2000, [4]int{10, 10, 10, 10}, 10).Shade, "not even the node's own fits")
	assert.Equal(t, shadeNothing, shadeOf(2000, 2000, [4]int{}, 10).Shade, "the month is spent")
}

// "it is more desirable to have the Nodes take priority over their plugins when it comes to error reporting."
// 「[Opus 5.5] As the pace grows, what matters less is held back first, and a different error is」
// 「[Opus 5.5] offered once a day.」
func TestWhatMattersLessIsHeldBackFirst(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	s := keptServer(t, func() time.Time { return now })
	ctx := context.Background()
	var sent []string
	send := func(made errors.Error, _ errors.Sender) bool { sent = append(sent, made.Source()); return true }
	failed := func(source string, severity errors.Severity) *errorSeen {
		return &errorSeen{made: errors.From(source).Make(errors.What{Severity: severity, Context: errors.Context{Surface: "here"}, Title: "failed"})}
	}
	offered := func(priority, many int) {
		for i := range many {
			_, err := s.nodeDB.Exec(`INSERT INTO errors_to_sentry (key, day, at, priority, sent) VALUES (?, ?, ?, ?, 0)`,
				"pace-"+strconv.Itoa(priority)+"-"+strconv.Itoa(i), "2026-12-06", now.Format(keptTime), priority)
			require.NoError(t, err)
		}
	}

	s.offerToSentry(ctx, map[string]*errorSeen{"a": failed("qntx", errors.Err), "b": failed("ramen", errors.Err), "c": failed("qntx", errors.Warn)}, send)
	assert.ElementsMatch(t, []string{"qntx", "ramen"}, sent, "on pace, every error goes and no warn does")

	sent = nil
	s.offerToSentry(ctx, map[string]*errorSeen{"a": failed("qntx", errors.Err)}, send)
	assert.Empty(t, sent, "a different error is offered once a day")

	offered(priorityPlugin, 200)
	sent = nil
	s.offerToSentry(ctx, map[string]*errorSeen{"d": failed("ramen", errors.Err)}, send)
	assert.Equal(t, []string{"ramen"}, sent, "plugins pace past the month, so only they are held back")

	offered(priorityAgents, 100)
	sent = nil
	s.offerToSentry(ctx, map[string]*errorSeen{"e": failed("ramen", errors.Err), "f": failed("qntx", errors.Err)}, send)
	assert.Equal(t, []string{"qntx"}, sent, "ramen is held back next, and the node's own still goes")

	ladder, err := s.ladder(ctx, now)
	require.NoError(t, err)
	assert.Equal(t, priorityPeers, ladder.Shade)
	assert.Equal(t, 4, ladder.Sent)
}
