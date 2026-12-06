package server

import (
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/teranos/QNTX/internal/logger"
	"github.com/teranos/QNTX/server/statusline"
)

// "I am okay with seeing the thing about sentry"
// "But Let's make it so that also other things can be shown"
// "So it's not always the sentry thing which would resolve itself anyways"
// "I imagine also seeing health and uptime related insights"
// "Think of the island as a temporary observability surface"
// "if there's room for 2nd thing It means that we can do 3rd and 4th thing as well by having it scroll by itself infrequently"
//
// 「[Opus 5.5] Under the refusal the island shows one insight at a time, and every insightTurn the next:」
// 「[Opus 5.5] health, uptime, what the node answered badly, what it holds, and Sentry's count. Each is two」
// 「[Opus 5.5] lines, what it is and what it says, read once when its turn begins, so nothing is pushed」
// 「[Opus 5.5] within a turn.」

// "Do we know how much screen-time we give any thing for a 8 or 7 h period?"
// 「[Opus 5.5] A turn is fifteen minutes: seven hours are 28 turns, and with four insights each is shown 7」
// 「[Opus 5.5] turns, 1h45m of the seven. About four pushes an hour, each one turn's insight.」
const insightTurn = 15 * time.Minute

// 「[Opus 5.5] insight is one thing the island shows under the refusal: its line, and what it says.」
type insight struct{ says, preview string }

// 「[Opus 5.5] insights is each that has something to say now, in the order they take turns.」
func insights(n statusline.StatusLineNode, refused logger.SentryRefusal) []insight {
	said := []insight{}

	// Health and uptime.
	health := []string{}
	if cpu, mem, ok := n.Pressure(); ok {
		health = append(health, "cpu "+strconv.Itoa(int(cpu))+"%", "mem "+strconv.Itoa(int(mem))+"%")
	}
	health = append(health, "heap "+statusline.ShortBytes(n.HeapBytes()), strconv.Itoa(n.Goroutines())+" goroutines")
	said = append(said, insight{says: "up " + statusline.ShortDuration(n.Uptime()), preview: strings.Join(health, " · ")})

	// What the node answered badly, and whom it turned away. Nothing of either is no insight.
	refusedCalls, broke := n.Answered()
	turnedAway, stale := n.Refusals()
	if refusedCalls > 0 || broke > 0 || turnedAway > 0 {
		said = append(said, insight{
			says: strconv.FormatInt(broke, 10) + " 5xx, " + strconv.FormatInt(refusedCalls, 10) + " 4xx answered",
			preview: strconv.FormatInt(turnedAway, 10) + " turned away, " +
				strconv.FormatInt(stale, 10) + " holding a token",
		})
	}

	// What it holds.
	holds := "attestations uncounted"
	if held, ok := n.Attestations(); ok {
		holds = strconv.Itoa(held) + " attestations"
	}
	said = append(said, insight{
		says: holds,
		preview: strconv.Itoa(n.Watchers()) + " watchers · " + strconv.Itoa(n.Schedules()) + " schedules · " +
			strconv.Itoa(n.Handlers()) + " handlers",
	})

	// Sentry's own count: the Error above says that it refuses, this says how much and how lately.
	said = append(said, insight{
		says:    "Sentry refused " + strconv.Itoa(refused.Times) + " answers",
		preview: "last " + refused.Last.UTC().Format("15:04") + " UTC, since " + refused.Since.UTC().Format("Jan 2 15:04") + " UTC",
	})
	return said
}

// 「[Opus 5.5] insightHeld is the turn the island is on and the insight it shows in it.」
var insightHeld struct {
	sync.Mutex
	turn  int64
	shown insight
	held  bool
}

// 「[Opus 5.5] insightNow is the insight whose turn it is: read when its turn begins, and the same until the next.」
func insightNow(n statusline.StatusLineNode, refused logger.SentryRefusal, now time.Time) insight {
	turn := now.Unix() / int64(insightTurn/time.Second)
	insightHeld.Lock()
	defer insightHeld.Unlock()
	if insightHeld.held && insightHeld.turn == turn {
		return insightHeld.shown
	}
	all := insights(n, refused)
	insightHeld.turn, insightHeld.shown, insightHeld.held = turn, all[turn%int64(len(all))], true
	return insightHeld.shown
}
