// Package namespaces holds the node's universes and is the only way to reach
// one.
//
// A namespace is reached by being handed a store, never by naming one. The
// method that opens a store by name is unexported and stays in this package,
// so a handler cannot call it: it asks at one of the doors instead, and each
// door is a different promise. Read hands back something that cannot write.
// Write refuses a namespace the admission may not reach. WriteAsPublic is the
// one door for input that no admission stands behind, and it refuses the two
// namespaces that hold the node's own records.
//
// The same move server/reach made for routes: what would let a caller do the
// wrong thing does not leave the package (ADR-026, ADR-027).
package namespaces

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/internal/slug"
	"github.com/teranos/QNTX/server/auth"
	errors "github.com/teranos/sacred-error"
)

// Opener opens one namespace: everything it holds, named at once. A backend
// that keeps namespaces has one; the rest keep a single universe and set none.
type Opener interface {
	OpenNamespace(name string, record storage.NamespaceRecord) (*Universe, error)
}

// Closer stops what a namespace runs for itself. An Opener that starts nothing
// per namespace does not have to be one.
type Closer interface {
	CloseNamespace(name string)
}

// AllCloser closes every namespace the node holds, the two it always has
// included, as the process ends. An Opener whose namespaces keep nothing
// unwritten does not have to be one.
type AllCloser interface {
	CloseAll()
}

// Ender removes what a namespace kept on this node once the store has ended
// it. An Opener that keeps nothing per namespace on disk does not have to be one.
type Ender interface {
	EndNamespace(name string) error
}

// inFlight is a namespace being opened: what a second caller waits on, and
// whether a switch-off or an end arrived before the open finished.
type inFlight struct {
	done      chan struct{}
	u         *Universe
	err       error
	forgotten bool
}

// Reading is the read half of an attestation store: what the node's own
// lookups want and the whole of what they may have. A caller holding one
// cannot write, so a lookup in system cannot become a write there by mistake.
type Reading interface {
	GetAttestations(filters ats.AttestationFilter) ([]*types.As, error)
}

// Held is the node's namespaces: the two it always has, and the ones it opens
// as they are asked for.
//
// A node serves the universes it has been handed. One that has been handed none
// says so when asked for one, which is what a server given nothing should do.
//
// open is keyed by slug and not by what was asked for: "Clean" and "clean" are
// one namespace, so they are one open store and never two.
type Held struct {
	mu   sync.Mutex
	open map[string]*Universe
	// opening is the namespaces being opened right now, by slug.
	opening map[string]*inFlight
	dflt    *Universe
	system  *Universe
	known   storage.Namespaces
	opener  Opener
	// starting is what a namespace does when it starts. Held opens a namespace;
	// what a namespace then runs for itself is the server's, so it is handed in
	// rather than known here.
	starting func(*Universe)
	// 「[Opus 5.5] stopping is what stops what starting started, as a namespace closes.」
	stopping func(*Universe)
	// 「[Opus 5.5] named is when each open namespace was last named at a door, by slug.」
	named map[string]time.Time
	// 「[Opus 5.5] clock is the node's clock; nil is time.Now.」
	clock func() time.Time
}

func (h *Held) now() time.Time {
	if h.clock == nil {
		return time.Now()
	}
	return h.clock()
}

// 「[Opus 5.5] SetStopping names what stops what a namespace started, called as it closes:」
// 「[Opus 5.5] switched off, ended, or resting. Never while the lock is held.」
func (h *Held) SetStopping(stopping func(*Universe)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stopping = stopping
}

// "I wonder if there is a way to make non system non default namespaces chill out sometimes if there isnt any activity for it"

// 「[Opus 5.5] Rest closes every namespace no door named for longer than idle, and says」
// 「[Opus 5.5] which. default and system are not among the ones opened here, so they never」
// 「[Opus 5.5] rest. A rested namespace is opened and started again by the next caller that」
// 「[Opus 5.5] names it. Zero idle rests none.」
func (h *Held) Rest(idle time.Duration) []string {
	if h == nil || idle <= 0 {
		return nil
	}
	h.mu.Lock()
	cutoff := h.now().Add(-idle)
	var resting []*Universe
	for key, u := range h.open {
		if h.named[key].After(cutoff) {
			continue
		}
		delete(h.open, key)
		delete(h.named, key)
		resting = append(resting, u)
	}
	closer, closes := h.opener.(Closer)
	stopping := h.stopping
	h.mu.Unlock()

	sort.Slice(resting, func(i, j int) bool { return resting[i].Name() < resting[j].Name() })
	var names []string
	for _, u := range resting {
		if stopping != nil {
			stopping(u)
		}
		if closes {
			closer.CloseNamespace(u.Name())
		}
		names = append(names, u.Name())
	}
	return names
}

// SetDefault names the universe a caller who names none acts in.
func (h *Held) SetDefault(u *Universe) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.dflt = u
}

// SetSystem names where the node keeps what it knows about itself. Nil is a
// backend that keeps no separate one.
func (h *Held) SetSystem(u *Universe) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.system = u
}

// SetKnown gives the backend's namespace list, which is what says whether a
// name is a namespace at all. Nil is a backend that keeps one universe.
func (h *Held) SetKnown(known storage.Namespaces) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.known = known
}

// SetOpener gives a way to reach a namespace created after the node started.
// Without it only the two it always has are reachable.
func (h *Held) SetOpener(opener Opener) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.opener = opener
}

// 「[Opus 5.6] Node is the node as its records log in: what it says of itself, and how it is let in at Google.」
type Node interface {
	IdentityToken(audience string) (string, error)
	GoogleRecordToken(ctx context.Context) (string, error)
}

// 「[Opus 5.6] LogsIn is an opener with records the node logs in to.」
type LogsIn interface {
	LogsInAs(node Node)
}

// 「[Opus 5.6] SetNode tells the opener who the node is, before anything opens a namespace.」
func (h *Held) SetNode(node Node) {
	h.mu.Lock()
	opener := h.opener
	h.mu.Unlock()
	if in, ok := opener.(LogsIn); ok {
		in.LogsInAs(node)
	}
}

// SetStarting names what a namespace runs when it starts. It is called once
// per namespace, as the namespace is opened, and never while the lock is held:
// what a namespace starts may reach back for the namespace that is starting.
func (h *Held) SetStarting(starting func(*Universe)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.starting = starting
}

// Forget drops an open namespace, so the next caller that names it opens it
// again and reads what its ns.toml says now.
//
// Switching one off has to reach the ones already open. A door held from before
// the switch would serve a namespace the node has been told to stop serving,
// and the switch would be a label rather than a state.
func (h *Held) Forget(namespace string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	u, wasOpen := h.open[slug.Of(namespace)]
	delete(h.open, slug.Of(namespace))
	delete(h.named, slug.Of(namespace))
	if in, opening := h.opening[slug.Of(namespace)]; opening {
		in.forgotten = true
	}
	closer, closes := h.opener.(Closer)
	stopping := h.stopping
	h.mu.Unlock()

	// Outside the lock. What a namespace runs for itself may reach back for the
	// namespace, the same reason starting one is done with the lock released.
	if wasOpen && u != nil && stopping != nil {
		stopping(u)
	}
	if wasOpen && closes && u != nil {
		closer.CloseNamespace(u.Name())
	}
}

// CloseAll closes every namespace as the process ends, so what each one holds
// unsent reaches the record before the process is gone (ADR-037). Nothing is
// served after it: no namespace stays open to serve from.
func (h *Held) CloseAll() {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.open = map[string]*Universe{}
	closer, closes := h.opener.(AllCloser)
	h.mu.Unlock()
	if closes {
		closer.CloseAll()
	}
}

// Known is the backend's namespace list, or nil on a backend that keeps one
// universe. The routes answer that rather than pretending there is a list.
func (h *Held) Known() storage.Namespaces {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.known
}

// KeepsSystem reports whether this node has a separate system store. Without
// one there are no lines in it to read, and that is not an error to say.
func (h *Held) KeepsSystem() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.system != nil
}

// Served is the universe a caller who names no namespace acts in, handed out
// whole. The subsystems that are not about namespaces at all — plugins,
// embeddings, the type registry, the watcher engine — hold this one and never
// ask for another.
func (h *Held) Served() ats.AttestationStore {
	return h.ServedUniverse().Store()
}

// ServedUniverse is that same universe whole, for the callers that need more of
// it than its attestations.
func (h *Held) ServedUniverse() *Universe {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.dflt
}

// TheNodesOwnRecords is where the node writes about itself, and it is the one
// writer here that no admission stands behind: the /auth/… routes are ANYONE
// because logging in cannot ask you to be logged in.
//
// What bounds it is not this package. The predicates are a closed vocabulary
// the node writes about itself and the actor is the node's own DID, both in
// server/auth. A backend that keeps no separate system store falls back to the
// one it has: the record is worth more in the wrong namespace than not written
// at all (ADR-027).
func (h *Held) TheNodesOwnRecords() ats.AttestationStore {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.system != nil {
		return h.system.Store()
	}
	return h.dflt.Store()
}

// ReadTheNodesOwnRecords hands back the store TheNodesOwnRecords writes into,
// as one that cannot write: what the node wrote about itself is read where it
// was written, on a backend that keeps a system store and on one that does not.
func (h *Held) ReadTheNodesOwnRecords() Reading {
	store := h.TheNodesOwnRecords()
	if store == nil {
		return nil
	}
	return store
}

// Read hands back a store that cannot write.
//
// The node reads its own lines — roles, words, reach, stand definitions — out
// of system in several places. Each of them holds this and so none of them can
// write there, which is most of what the audit in ADR-027 had to check by
// hand.
func (h *Held) Read(namespace string) (Reading, error) {
	// 「[Opus 5.5, Fable 5.2] What the node wrote about itself is read where it was written: on a」
	// 「[Opus 5.5, Fable 5.2] backend that keeps no system, that is default (ReadTheNodesOwnRecords).」
	if namespace == auth.NamespaceSystem && !h.KeepsSystem() {
		if reading := h.ReadTheNodesOwnRecords(); reading != nil {
			return reading, nil
		}
	}
	u, err := h.universeIn(namespace)
	if err != nil {
		return nil, err
	}
	return u.Store(), nil
}

// 「[Opus 5.6] MadeIn says how many attestations a namespace was given in [start, end], by the start of」
// 「[Opus 5.6] each `every`. counted is false for one that has no sqlite of its own to count in.」
func (h *Held) MadeIn(ctx context.Context, namespace string, start, end time.Time, every time.Duration) (made map[int64]int, counted bool, err error) {
	if namespace == auth.NamespaceSystem && !h.KeepsSystem() {
		return nil, false, nil
	}
	u, err := h.universeIn(namespace)
	if err != nil {
		return nil, false, err
	}
	if u.Sqlite() == nil {
		return nil, false, nil
	}
	made, err = storage.MadeIn(ctx, u.Sqlite(), start, end, every)
	return made, true, err
}

// Write hands back a store for the namespace an admission acts in. system is
// visible to SUPER and above and to a role held in system, and nothing else
// decides (ADR-027).
//
// The admission is a parameter rather than something read off a request
// elsewhere, so a write cannot be made without passing the thing that would
// refuse it.
func (h *Held) Write(admitted auth.Admission, namespace string) (ats.AttestationStore, error) {
	u, err := h.Universe(admitted, namespace)
	if err != nil {
		return nil, err
	}
	return u.Store(), nil
}

// Universe hands back the universe an admission acts in, whole. Same guard as
// Write, and the door for everything a namespace holds beyond its attestations.
// An admission reaches the namespaces it names, and naming none reaches none.
func (h *Held) Universe(admitted auth.Admission, namespace string) (*Universe, error) {
	if namespace == auth.NamespaceSystem {
		if !admitted.MaySeeSystem() {
			return nil, NotServed{Asked: namespace}
		}
		return h.universeIn(namespace)
	}
	if !admitted.MayActIn(namespace) {
		return nil, NotServed{Asked: namespace}
	}
	return h.universeIn(namespace)
}

// Serves is a namespace's name as it was created, refused when the node does
// not serve it. It hands back no store to read or write.
func (h *Held) Serves(namespace string) (string, error) {
	u, err := h.universeIn(namespace)
	if err != nil {
		return "", err
	}
	return u.Name(), nil
}

// ScheduledRun hands back the universe a schedule's run acts in: the namespace
// its creator acted in, as the sigil call that created it was admitted.
func (h *Held) ScheduledRun(namespace string) (*Universe, error) {
	return h.universeIn(namespace)
}

// OfPlugin hands back the store of the namespace a plugin's record names, so
// the plugin stands where ROOT put it rather than in the served universe
// (ADR-046). system is refused: no plugin acts where the node keeps its own records.
func (h *Held) OfPlugin(namespace string) (ats.AttestationStore, error) {
	if namespace == auth.NamespaceSystem {
		return nil, NotServed{Asked: namespace}
	}
	u, err := h.universeIn(namespace)
	if err != nil {
		return nil, err
	}
	return u.Store(), nil
}

// OfStandingRow hands back the store of the namespace a standing row landed
// in, for what its built-in writes beside the row. system is refused: what a
// built-in takes in from outside is never a record the node keeps of itself.
func (h *Held) OfStandingRow(namespace string) (ats.AttestationStore, error) {
	if namespace == auth.NamespaceSystem {
		return nil, NotServed{Asked: namespace}
	}
	u, err := h.universeIn(namespace)
	if err != nil {
		return nil, err
	}
	return u.Store(), nil
}

// WriteWhatTheNodeKnowsOfItself hands back the system store for a line about
// the node rather than about the world: a role grant, a reach line, a word
// line, a stand's definition. These land in system whatever namespace their
// writer acts in, because that is where the node keeps what it knows about
// itself.
//
// Writing there is not seeing there. Who may write one of these is settled
// before this is called — by the reach table for the route, and by the grant
// and reach checks in the handler — and a coordinator who may grant a role in
// their own namespace does not thereby see system. So this door asks for no
// admission, and takes its name from what it is for (ADR-027).
func (h *Held) WriteWhatTheNodeKnowsOfItself() (ats.AttestationStore, error) {
	// 「[Opus 5.5, Fable 5.2] A backend that keeps no system writes it where TheNodesOwnRecords does:」
	// 「[Opus 5.5, Fable 5.2] worth more in the wrong namespace than not written at all (ADR-027).」
	if !h.KeepsSystem() {
		if store := h.TheNodesOwnRecords(); store != nil {
			return store, nil
		}
	}
	u, err := h.universeIn(auth.NamespaceSystem)
	if err != nil {
		return nil, err
	}
	return u.Store(), nil
}

// WriteAsPublic hands back a store for input that no admission stands behind —
// a stand's arrivals off an ANYONE route (ADR-035).
//
// system and default hold the node's own records: users, tokens, grants. A
// stranger's write does not land in either, and the refusal is here rather
// than in the handler so that a second public writer cannot be added without
// it.
func (h *Held) WriteAsPublic(namespace string) (ats.AttestationStore, error) {
	if !PublicMay(namespace) {
		return nil, NotServed{Asked: namespace}
	}
	u, err := h.universeIn(namespace)
	if err != nil {
		return nil, err
	}
	return u.Store(), nil
}

// PublicMay reports whether a namespace may take a write that no admission
// stands behind: any namespace but the two the node keeps for itself.
func PublicMay(namespace string) bool {
	return namespace != "" &&
		namespace != auth.NamespaceSystem &&
		namespace != auth.NamespaceDefault()
}

// Ended removes what an ended namespace kept on this node, after Forget and
// after the store has ended it, so a namespace made later under the name
// starts empty rather than with the rows of the one before.
func (h *Held) Ended(namespace string) error {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	ender, ends := h.opener.(Ender)
	h.mu.Unlock()
	if !ends {
		return nil
	}
	return ender.EndNamespace(namespace)
}

// universeIn returns one namespace whole, opening it the first time it is asked
// for. Unexported, and every door above goes through it: a caller that could
// reach this could name a namespace nothing decided it may have.
func (h *Held) universeIn(namespace string) (*Universe, error) {
	// A caller reaches a universe by being given one, and this node was given
	// none to give. Saying so is the answer; crashing on the way is not.
	if h == nil {
		return nil, NotServed{Asked: namespace}
	}
	h.mu.Lock()

	switch namespace {
	case auth.NamespaceDefault():
		defer h.mu.Unlock()
		return h.dflt, nil
	case auth.NamespaceSystem:
		defer h.mu.Unlock()
		if h.system == nil {
			return nil, NotServed{Asked: namespace}
		}
		return h.system, nil
	}
	if h.opener == nil || h.known == nil {
		h.mu.Unlock()
		return nil, NotServed{Asked: namespace}
	}
	key := slug.Of(namespace)
	if u, ok := h.open[key]; ok {
		h.markNamed(key)
		h.mu.Unlock()
		return u, nil
	}

	// One open per namespace, and none of it under the lock: a take-in copies a
	// namespace's history, and default and system are served while it does.
	if in, ok := h.opening[key]; ok {
		h.mu.Unlock()
		<-in.done
		return in.u, in.err
	}
	in := &inFlight{done: make(chan struct{})}
	if h.opening == nil {
		h.opening = map[string]*inFlight{}
	}
	h.opening[key] = in
	known, opener, starting := h.known, h.opener, h.starting
	h.mu.Unlock()

	in.u, in.err = openOne(known, opener, namespace)

	h.mu.Lock()
	delete(h.opening, key)
	forgotten := in.forgotten
	if in.err == nil && !forgotten {
		if h.open == nil {
			h.open = map[string]*Universe{}
		}
		h.open[key] = in.u
		h.markNamed(key)
	}
	closer, closes := opener.(Closer)
	h.mu.Unlock()

	// Switched off or ended while it opened: what the open made is closed, and
	// the callers are told rather than handed a namespace nothing serves.
	if in.err == nil && forgotten {
		name := in.u.Name()
		if closes {
			closer.CloseNamespace(name)
		}
		in.u, in.err = nil, errors.Newf("%s was switched off or ended while it was being opened", name)
	}
	close(in.done)
	if in.err != nil {
		return nil, in.err
	}
	// A namespace that has been opened has not yet run. Starting it is done
	// once, and the map holds it first, so a caller reaching back gets it.
	if starting != nil {
		starting(in.u)
	}
	return in.u, nil
}

// openOne is the slow half of opening a namespace: the list, the refusal of a
// disabled one, and the backend's open.
func openOne(known storage.Namespaces, opener Opener, namespace string) (*Universe, error) {
	// Opening writes a prefix at the location on the first flush, so a name
	// nobody created would become the namespace it misspelled.
	listed, err := known.List()
	if err != nil {
		return nil, errors.Wrapf(err, "cannot tell whether %s exists", namespace)
	}
	// A door is keyed by slug and a namespace keeps the name it was created
	// with, so what opens the store is the store's name and never the key.
	found, err := Named(listed, namespace)
	if err != nil {
		return nil, err
	}
	// A disabled namespace refuses reads (ADR-027). Nothing wrote an ns.toml for
	// the ones that predate the file, and nobody said those were off; what
	// they hold is Parquet at the location, which is all they are made of.
	record := storage.NamespaceRecord{Kind: storage.RecordParquet}
	if found.Unread != nil {
		return nil, errors.Wrapf(found.Unread, "what %s is was not read, so it is not opened", found.Name)
	}
	if d := found.Definition; d != nil {
		if !d.Enabled {
			return nil, Disabled{Asked: found.Name}
		}
		record = d.Record
	}
	u, err := opener.OpenNamespace(found.Name, record)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to open the universe %s", found.Name)
	}
	return u, nil
}

// 「[Opus 5.5] markNamed is a namespace named at a door now. Called with the lock held.」
func (h *Held) markNamed(key string) {
	if h.named == nil {
		h.named = map[string]time.Time{}
	}
	h.named[key] = h.now()
}
