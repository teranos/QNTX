package namespaces

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/server/auth"
)

// "I wonder if there is a way to make non system non default namespaces chill
// 「[Opus 5.5] out sometimes if there isnt any activity for it, or make it share the process"」

// 「[Opus 5.5] restingOpener opens every namespace with its own watchers and records, in」
// 「[Opus 5.5] order, what was stopped and closed.」
type restingOpener struct {
	mu   sync.Mutex
	said []string
}

func (o *restingOpener) OpenNamespace(name string, _ storage.NamespaceRecord) (*Universe, error) {
	return mustMake(name, nothing{}, watchersOf{namespace: name}), nil
}

func (o *restingOpener) CloseNamespace(name string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.said = append(o.said, "closed "+name)
}

func (o *restingOpener) seen() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string{}, o.said...)
}

// 「[Opus 5.5] atClock is a node's clock a test moves by hand.」
type atClock struct{ at time.Time }

func (c *atClock) now() time.Time { return c.at }

func resting(t *testing.T, names ...string) (*Held, *restingOpener, *atClock, *[]string) {
	t.Helper()
	opener := &restingOpener{}
	held := serving(names, opener)
	clock := &atClock{at: time.Date(2026, 12, 11, 3, 0, 0, 0, time.UTC)}
	held.clock = clock.now
	var started []string
	held.SetStarting(func(u *Universe) { started = append(started, u.Name()) })
	held.SetStopping(func(u *Universe) {
		opener.mu.Lock()
		defer opener.mu.Unlock()
		opener.said = append(opener.said, "stopped "+u.Name())
	})
	return held, opener, clock, &started
}

// 「[Opus 5.5] A namespace nothing named for longer than idle rests: what it started is」
// 「[Opus 5.5] stopped, then what it holds is closed. The next caller that names it opens」
// 「[Opus 5.5] and starts it again.」
func TestAnIdleNamespaceRests(t *testing.T) {
	held, opener, clock, started := resting(t, "clean")

	_, err := held.Read("clean")
	require.NoError(t, err)

	clock.at = clock.at.Add(59 * time.Minute)
	assert.Empty(t, held.Rest(time.Hour), "a namespace named 59 minutes ago rested")

	clock.at = clock.at.Add(2 * time.Minute)
	assert.Equal(t, []string{"clean"}, held.Rest(time.Hour))
	assert.Equal(t, []string{"stopped clean", "closed clean"}, opener.seen(),
		"what a resting namespace started was not stopped before what it holds was closed")

	_, err = held.Read("clean")
	require.NoError(t, err, "a rested namespace was not opened again")
	assert.Equal(t, []string{"clean", "clean"}, *started, "a rested namespace did not start again when named")
}

// 「[Opus 5.5] Being named is activity: each door through which a namespace is reached」
// 「[Opus 5.5] moves when it was last named.」
func TestNamingANamespaceKeepsItAwake(t *testing.T) {
	held, opener, clock, _ := resting(t, "clean")

	_, err := held.Universe(auth.Admitted(auth.LevelRoot), "clean")
	require.NoError(t, err)
	clock.at = clock.at.Add(50 * time.Minute)
	_, err = held.OfPlugin("clean")
	require.NoError(t, err)
	clock.at = clock.at.Add(50 * time.Minute)

	assert.Empty(t, held.Rest(time.Hour), "a namespace named 50 minutes ago rested")
	assert.Empty(t, opener.seen())
}

// 「[Opus 5.5] default and system are the node's own, and never rest.」
func TestDefaultAndSystemNeverRest(t *testing.T) {
	held, opener, clock, _ := resting(t, "clean")
	held.SetDefault(mustMake(auth.NamespaceDefault, nothing{}, nil))
	held.SetSystem(mustMake(auth.NamespaceSystem, nothing{}, nil))

	_, err := held.Read(auth.NamespaceDefault)
	require.NoError(t, err)
	_, err = held.Read(auth.NamespaceSystem)
	require.NoError(t, err)

	clock.at = clock.at.Add(48 * time.Hour)
	assert.Empty(t, held.Rest(time.Hour))
	assert.Empty(t, opener.seen())
}

// 「[Opus 5.5] Switching a namespace off stops what it started too, so switching it on again」
// 「[Opus 5.5] starts one of each rather than a second beside the first.」
func TestSwitchingOffStopsWhatANamespaceStarted(t *testing.T) {
	held, opener, _, _ := resting(t, "clean")

	_, err := held.Read("clean")
	require.NoError(t, err)

	held.Forget("clean")
	assert.Equal(t, []string{"stopped clean", "closed clean"}, opener.seen())
}

// 「[Opus 5.5] No idle is no rest: a node whose am.toml names none keeps every namespace」
// 「[Opus 5.5] open, as it did before.」
func TestNoIdleIsNoRest(t *testing.T) {
	held, opener, clock, _ := resting(t, "clean")

	_, err := held.Read("clean")
	require.NoError(t, err)
	clock.at = clock.at.Add(48 * time.Hour)

	assert.Empty(t, held.Rest(0))
	assert.Empty(t, opener.seen())
}
