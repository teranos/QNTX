package herdr

// "And make a start on Phase four"
//
// 「[Opus 5.5] Phase four of herdr: one hc events feed for done and needs-someone. A Feed」
// 「[Opus 5.5] is one subscription to a core's events: the core's terminals as it last」
// 「[Opus 5.5] said them, kept whole from its snapshot and every change after, so what」
// 「[Opus 5.5] the node knows of them is heard when it happens, not asked again on a timer.」

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.5] followAgain is how long a feed that lost its core waits before it」
// 「[Opus 5.5] subscribes again.」
var followAgain = 5 * time.Second

// 「[Opus 5.5] heardWithin is how long a feed waits for a line before it takes the core」
// 「[Opus 5.5] for gone: the core says a heartbeat every 15 s (events.subscribe).」
var heardWithin = 45 * time.Second

// 「[Opus 5.5] Feed is one core's terminals as its events say them.」
type Feed struct {
	core Core

	mu        sync.Mutex
	terminals map[string]Terminal // by address
	seq       int64
	following bool
	err       error
	changed   chan struct{}
}

// 「[Opus 5.5] Follow subscribes to core's events until ctx ends, and again whenever the」
// 「[Opus 5.5] core is lost: each subscription starts from a snapshot of the core whole.」
func Follow(ctx context.Context, core Core) *Feed {
	f := &Feed{core: core, terminals: map[string]Terminal{}, changed: make(chan struct{}), err: errors.New("the core was not heard yet")}
	go func() {
		for ctx.Err() == nil {
			err := f.follow(ctx)
			f.lose(err)
			if errors.Is(err, errMissed) {
				continue
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(followAgain):
			}
		}
	}()
	return f
}

// 「[Opus 5.5] followed is each core this process follows, on one feed each.」
var followed struct {
	sync.Mutex
	by map[Core]*Feed
}

// "In terms of making a big push on the herdr-core phases work."
//
// 「[Opus 5.5] FeedOf is the one feed this process follows core on, from the first time it」
// 「[Opus 5.5] is asked for until the process ends.」
func FeedOf(core Core) *Feed {
	followed.Lock()
	defer followed.Unlock()
	if f := followed.by[core]; f != nil {
		return f
	}
	if followed.by == nil {
		followed.by = map[Core]*Feed{}
	}
	f := Follow(context.Background(), core)
	followed.by[core] = f
	return f
}

// 「[Opus 5.5] Heard is every terminal the core holds: as its feed last heard it, or, while」
// 「[Opus 5.5] the feed does not hear the core, as the core answers asked.」
func (c Core) Heard(ctx context.Context) ([]Terminal, error) {
	if terminals, err := FeedOf(c).Terminals(); err == nil {
		return terminals, nil
	}
	return c.Terminals(ctx)
}

// 「[Opus 5.5] Terminal is the terminal named name as the feed last heard it: the live one」
// 「[Opus 5.5] of that name, or the last started. held is whether the feed holds one; an」
// 「[Opus 5.5] error says why the feed does not hear the core now.」
func (f *Feed) Terminal(name string) (found Terminal, held bool, err error) {
	terminals, err := f.Terminals()
	if err != nil {
		return Terminal{}, false, err
	}
	for _, t := range terminals {
		if t.Name != name {
			continue
		}
		switch {
		case !held, t.State == "live" && found.State != "live", t.State == found.State && t.CreatedMS > found.CreatedMS:
			found, held = t, true
		}
	}
	return found, held, nil
}

// 「[Opus 5.5] Terminals is every terminal the core holds, as the feed last heard it; an」
// 「[Opus 5.5] error says why the feed does not hear the core now.」
func (f *Feed) Terminals() ([]Terminal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.following {
		return nil, f.err
	}
	held := make([]Terminal, 0, len(f.terminals))
	for _, t := range f.terminals {
		held = append(held, t)
	}
	sort.Slice(held, func(i, j int) bool { return held[i].Address < held[j].Address })
	return held, nil
}

// 「[Opus 5.5] Changed is closed at the next change the feed hears, or when it loses or」
// 「[Opus 5.5] finds its core again.」
func (f *Feed) Changed() <-chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.changed
}

// 「[Opus 5.5] tell wakes whoever waits on Changed. Held under mu.」
func (f *Feed) tell() {
	close(f.changed)
	f.changed = make(chan struct{})
}

func (f *Feed) lose(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err == nil {
		err = errors.New("the core ended the feed")
	}
	f.following, f.err = false, err
	f.tell()
}

// 「[Opus 5.5] errMissed is the core saying the feed fell behind: it subscribes again, and」
// 「[Opus 5.5] starts from the core whole.」
var errMissed = errors.New("the feed fell behind the core, which said it missed events")

// 「[Opus 5.5] event is one change the core says: of which terminal, and what changed.」
type event struct {
	Type     string          `json:"type"`
	Terminal string          `json:"terminal"`
	Seq      int64           `json:"seq"`
	Data     json.RawMessage `json:"data"`
}

// 「[Opus 5.5] follow is one subscription, from its snapshot until the core is lost.」
func (f *Feed) follow(ctx context.Context) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	lines, closeIt, said, err := f.core.stream(ctx, "events.subscribe", map[string]any{})
	if err != nil {
		return err
	}
	defer closeIt()
	// 「[Opus 5.5] A core that says nothing, not even its heartbeat, is taken for gone.」
	quiet := time.AfterFunc(heardWithin, stop)
	defer quiet.Stop()
	first := true
	for {
		line, err := lines.ReadBytes('\n')
		if err != nil {
			if ctx.Err() != nil && quiet.Stop() {
				return errors.Wrap(ctx.Err(), "the feed was ended")
			}
			if ctx.Err() != nil {
				return errors.Newf("the core said nothing for %s, not even its heartbeat", heardWithin)
			}
			if hc := said(); hc != "" {
				return errors.Wrapf(err, "the core's events ended, and hc said: %s", hc)
			}
			return errors.Wrap(err, "the core's events ended")
		}
		quiet.Reset(heardWithin)
		if first {
			first = false
			if err := f.snapshot(line); err != nil {
				return err
			}
			continue
		}
		var said struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(line, &said); err != nil {
			return errors.Wrapf(err, "the core said what is no event: %s", line)
		}
		switch said.Method {
		case "event":
			var e event
			if err := json.Unmarshal(said.Params, &e); err != nil {
				return errors.Wrapf(err, "the core said an event that did not read: %s", said.Params)
			}
			if err := f.apply(e); err != nil {
				return err
			}
		case "missed":
			return errMissed
		}
	}
}

// 「[Opus 5.5] snapshot takes the core's answer to the subscription: every terminal it」
// 「[Opus 5.5] holds, and the sequence its events go on from.」
func (f *Feed) snapshot(line []byte) error {
	var answer struct {
		Result *struct {
			Seq       int64      `json:"seq"`
			Terminals []Terminal `json:"terminals"`
		} `json:"result"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
			Data    struct {
				Kind string `json:"kind"`
			} `json:"data"`
		} `json:"error"`
	}
	if err := json.Unmarshal(line, &answer); err != nil {
		return errors.Wrapf(err, "the core's answer to events.subscribe did not read: %s", line)
	}
	if answer.Error != nil {
		return errors.WithStack(&Refused{Method: "events.subscribe", Kind: answer.Error.Data.Kind, Message: answer.Error.Message, Code: answer.Error.Code})
	}
	// 「[Opus 5.5] A snapshot names the terminals, none as an empty list: an answer that names」
	// 「[Opus 5.5] none is no core's snapshot, and taken for one the feed would say none is held.」
	if answer.Result == nil || answer.Result.Terminals == nil {
		return errors.Newf("the core answered events.subscribe with no snapshot: %s", line)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.terminals = make(map[string]Terminal, len(answer.Result.Terminals))
	for _, t := range answer.Result.Terminals {
		f.terminals[t.Address] = t
	}
	f.seq, f.following, f.err = answer.Result.Seq, true, nil
	f.tell()
	return nil
}

// 「[Fable 5.2] errUnread is a change this feed does not know: it subscribes again, and starts」
// 「[Fable 5.2] from the core whole, so what it holds is what the core said of the terminal.」
var errUnread = errors.New("the core said a change the feed does not read")

// 「[Opus 5.5, Fable 5.2] apply takes one change into the terminals. One the snapshot already」
// 「[Opus 5.5, Fable 5.2] held is not taken twice.」
//
// 「[Fable 5.2] Each change says one thing, and only that is taken from it: whether a terminal is」
// 「[Fable 5.2] live is said by created, finished and removed alone. Taking every field of every」
// 「[Fable 5.2] change, a foreground change named the terminal "sleep" (CI, 2026-12-13), and a turn」
// 「[Fable 5.2] that was done made its session one that had ended, its answer thrown away (q,」
// 「[Fable 5.2] 2026-12-17 07:58:05).」
func (f *Feed) apply(e event) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if e.Seq <= f.seq {
		return nil
	}
	unread := func(err error) error { return errors.Wrapf(err, "a %s of %s: %s", e.Type, e.Terminal, e.Data) }
	t, held := f.terminals[e.Terminal]
	switch e.Type {
	case "created":
		t = Terminal{}
		if err := json.Unmarshal(e.Data, &t); err != nil {
			return unread(err)
		}
		if t.Address == "" {
			t.Address = e.Terminal
		}
	case "removed":
		f.seq = e.Seq
		delete(f.terminals, e.Terminal)
		f.tell()
		return nil
	case "finished":
		if !held {
			return unread(errUnread)
		}
		// 「[Fable 5.2] Null once its program exited, as terminal.get says it.」
		t.State, t.Status = "finished", nil
	case "status":
		if !held {
			return unread(errUnread)
		}
		var said struct {
			Status   *Status `json:"status"`
			StatusMS int64   `json:"status_ms"`
		}
		if err := json.Unmarshal(e.Data, &said); err != nil {
			return unread(err)
		}
		t.Status, t.StatusMS = said.Status, said.StatusMS
	case "labels":
		if !held {
			return unread(errUnread)
		}
		// 「[Opus 5.5] Labels come whole: one taken off is not in them.」
		var said struct {
			Labels map[string]string `json:"labels"`
		}
		if err := json.Unmarshal(e.Data, &said); err != nil {
			return unread(err)
		}
		t.Labels = said.Labels
	case "turn", "title", "size", "keep", "foreground", "doc":
		// 「[Fable 5.2] Nothing the node holds of a terminal.」
		f.seq = e.Seq
		return nil
	default:
		return unread(errUnread)
	}
	f.seq = e.Seq
	f.terminals[e.Terminal] = t
	f.tell()
	return nil
}

// 「[Opus 5.5] stream asks the core one thing and keeps the connection, each line after」
// 「[Opus 5.5] the answer read from it, until ctx ends or closeIt is called. said is what」
// 「[Opus 5.5] hc said on its stderr by then.」
func (c Core) stream(ctx context.Context, method string, params any) (lines *bufio.Reader, closeIt func(), said func() string, err error) {
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		return nil, nil, nil, errors.Wrapf(err, "what %s takes did not marshal", method)
	}
	body = append(body, '\n')
	switch {
	case c.Socket != "":
		var dialer net.Dialer
		conn, err := dialer.DialContext(ctx, "unix", c.Socket)
		if err != nil {
			return nil, nil, nil, errors.Wrapf(err, "herdr-core at %s was not reached to %s", c.Socket, method)
		}
		stopped := context.AfterFunc(ctx, func() { _ = conn.Close() })
		if _, err := conn.Write(body); err != nil {
			stopped()
			_ = conn.Close()
			return nil, nil, nil, errors.Wrapf(err, "%s was not said to herdr-core", method)
		}
		return bufio.NewReaderSize(conn, 1<<20), func() { stopped(); _ = conn.Close() }, func() string { return "" }, nil
	case c.HC != "":
		cmd := c.connect(ctx)
		in, err := cmd.StdinPipe()
		if err != nil {
			return nil, nil, nil, errors.Wrapf(err, "%s connect has no stdin to say %s on", c.HC, method)
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			return nil, nil, nil, errors.Wrapf(err, "%s connect has no stdout to read %s from", c.HC, method)
		}
		stderr := &lockedBuffer{}
		cmd.Stderr = stderr
		if err := cmd.Start(); err != nil {
			return nil, nil, nil, errors.Wrapf(err, "%s connect did not start to %s", c.HC, method)
		}
		closeIt := func() {
			_ = in.Close()
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			_ = cmd.Wait()
		}
		if _, err := in.Write(body); err != nil {
			closeIt()
			return nil, nil, nil, errors.Wrapf(err, "%s was not said to %s connect", method, c.HC)
		}
		return bufio.NewReaderSize(out, 1<<20), closeIt, func() string { closeIt(); return stderr.said() }, nil
	default:
		return nil, nil, nil, errors.Newf("no herdr-core is held to ask %s of", method)
	}
}

// 「[Opus 5.5] lockedBuffer keeps what hc says on stderr while the feed reads its stdout.」
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) said() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(b.buf.String())
}
