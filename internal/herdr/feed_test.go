package herdr

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 「[Opus 5.5] coreSaying stands in for a core's events.subscribe: each connection is」
// 「[Opus 5.5] answered with the lines said gives for it, by its count from 0, as herdr-core」
// 「[Opus 5.5] 0.1.23 says them on q, and kept open until the test ends.」
func coreSaying(t *testing.T, said func(n int) []string) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "hc")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "default.sock")
	listener, err := net.Listen("unix", socket)
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	var count atomic.Int64
	var held sync.Mutex
	conns := []net.Conn{}
	t.Cleanup(func() {
		held.Lock()
		defer held.Unlock()
		for _, conn := range conns {
			_ = conn.Close()
		}
	})
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			held.Lock()
			conns = append(conns, conn)
			held.Unlock()
			n := int(count.Add(1) - 1)
			go func() {
				line, _ := bufio.NewReader(conn).ReadBytes('\n')
				var call struct {
					Method string `json:"method"`
				}
				_ = json.Unmarshal(line, &call)
				if call.Method != "events.subscribe" {
					_ = conn.Close()
					return
				}
				for _, l := range said(n) {
					_, _ = conn.Write([]byte(l + "\n"))
				}
			}()
		}
	}()
	return socket
}

// 「[Opus 5.5] heldUntil waits for the feed to hold what holds says, or fails the test.」
func heldUntil(t *testing.T, f *Feed, holds func([]Terminal, error) bool) []Terminal {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		changed := f.Changed()
		terminals, err := f.Terminals()
		if holds(terminals, err) {
			return terminals
		}
		select {
		case <-changed:
		case <-deadline:
			t.Fatalf("the feed did not come to hold it: %v, %v", terminals, err)
		}
	}
}

func named(terminals []Terminal, address string) (Terminal, bool) {
	for _, t := range terminals {
		if t.Address == address {
			return t, true
		}
	}
	return Terminal{}, false
}

// 「[Opus 5.5] The feed holds the core's terminals from its snapshot and each change」
// 「[Opus 5.5] after: one created whole, labels whole, a status, one finished, one removed;」
// 「[Opus 5.5] a change the snapshot already held is not taken twice.」
func TestAFeedHoldsWhatTheCoreSaysAsItSaysIt(t *testing.T) {
	socket := coreSaying(t, func(int) []string {
		return []string{
			`{"id":1,"jsonrpc":"2.0","result":{"channel":null,"seq":10,"terminals":[{"address":"t1","name":"qntx-s1","state":"live","labels":{"qntx-session":"s-1","qntx-sent":"0"},"status":{"state":"idle"},"status_ms":5}]}}`,
			`{"jsonrpc":"2.0","method":"event","params":{"data":{"labels":{"old":"1"}},"seq":9,"terminal":"t1","type":"labels"}}`,
			`{"jsonrpc":"2.0","method":"event","params":{"data":{"address":"t2","name":"phase4-probe","state":"live","labels":{"probe":"1"},"status":null},"seq":11,"terminal":"t2","type":"created"}}`,
			`{"jsonrpc":"2.0","method":"event","params":{"data":{"argv":["/bin/sleep","2"],"cwd":"/","name":"sleep","pid":7},"seq":12,"terminal":"t2","type":"foreground"}}`,
			`{"jsonrpc":"2.0","method":"event","params":{"data":{"labels":{"qntx-session":"s-1"}},"seq":13,"terminal":"t1","type":"labels"}}`,
			`{"jsonrpc":"2.0","method":"event","params":{"data":{"status":{"state":"blocked","kind":"permission","msg":"Bash wants to run git push"},"status_ms":20},"seq":14,"terminal":"t1","type":"status"}}`,
			`{"jsonrpc":"2.0","method":"event","params":{"data":{"exit_code":0,"finished_ms":30,"reason":"exited","signal":null},"seq":15,"terminal":"t2","type":"finished"}}`,
			`{"jsonrpc":"2.0","method":"heartbeat","params":{"seq":15}}`,
			`{"jsonrpc":"2.0","method":"event","params":{"data":{"address":"t3","name":"last","state":"live"},"seq":16,"terminal":"t3","type":"created"}}`,
		}
	})
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	f := Follow(ctx, Core{Socket: socket})

	terminals := heldUntil(t, f, func(ts []Terminal, err error) bool { _, last := named(ts, "t3"); return err == nil && last })
	one, held := named(terminals, "t1")
	require.True(t, held)
	assert.Equal(t, map[string]string{"qntx-session": "s-1"}, one.Labels, "labels are taken whole, and the old event is not taken")
	assert.True(t, one.Blocked())
	assert.Equal(t, "Bash wants to run git push", one.Status.Msg)
	assert.Equal(t, int64(20), one.StatusMS)
	two, held := named(terminals, "t2")
	require.True(t, held)
	assert.Equal(t, "finished", two.State)
	assert.Equal(t, "phase4-probe", two.Name, "a foreground change names the program, not the terminal")

	socketRemoves := coreSaying(t, func(int) []string {
		return []string{
			`{"id":1,"jsonrpc":"2.0","result":{"seq":1,"terminals":[{"address":"t1","name":"a","state":"live"}]}}`,
			`{"jsonrpc":"2.0","method":"event","params":{"data":{},"seq":2,"terminal":"t1","type":"removed"}}`,
		}
	})
	g := Follow(ctx, Core{Socket: socketRemoves})
	heldUntil(t, g, func(ts []Terminal, err error) bool { return err == nil && len(ts) == 0 })
}

// 「[Fable 5.2] The events are herdr-core 0.1.23's own, as it said them of a program that」
// 「[Fable 5.2] ended one turn done and the next blocked: the terminal is live throughout, and」
// 「[Fable 5.2] blocked is still shown to a person.」
func TestASessionIsLiveAfterItsTurnEnded(t *testing.T) {
	saying := func(upTo int) *Feed {
		lines := []string{
			`{"id":1,"jsonrpc":"2.0","result":{"channel":null,"seq":3,"terminals":[{"address":"t1","name":"qntx-s1","state":"live","status":{"state":"working"},"status_ms":1797509808430,"turn":0}]}}`,
			`{"jsonrpc":"2.0","method":"event","params":{"data":{"records":{},"reported":true,"status":{"state":"done"},"status_ms":1797509810389},"seq":7,"terminal":"t1","type":"status"}}`,
			`{"jsonrpc":"2.0","method":"event","params":{"data":{"state":"done","turn":1},"seq":8,"terminal":"t1","type":"turn"}}`,
			`{"jsonrpc":"2.0","method":"event","params":{"data":{"records":{},"reported":true,"status":{"kind":"permission","state":"blocked"},"status_ms":1797509812295},"seq":11,"terminal":"t1","type":"status"}}`,
			`{"jsonrpc":"2.0","method":"event","params":{"data":{"state":"blocked","turn":2},"seq":12,"terminal":"t1","type":"turn"}}`,
		}[:upTo]
		// 「[Fable 5.2] The last line marks that every line before it was taken.」
		lines = append(lines, `{"jsonrpc":"2.0","method":"event","params":{"data":{"address":"t9","name":"last","state":"live"},"seq":99,"terminal":"t9","type":"created"}}`)
		ctx, stop := context.WithCancel(context.Background())
		t.Cleanup(stop)
		f := Follow(ctx, Core{Socket: coreSaying(t, func(int) []string { return lines })})
		heldUntil(t, f, func(ts []Terminal, err error) bool { _, last := named(ts, "t9"); return err == nil && last })
		return f
	}

	done, held, err := saying(3).Terminal("qntx-s1")
	require.NoError(t, err)
	require.True(t, held)
	assert.Equal(t, "live", done.State, "the session is open after its turn ended")
	assert.Equal(t, "done", done.Status.State)

	blocked, held, err := saying(5).Terminal("qntx-s1")
	require.NoError(t, err)
	require.True(t, held)
	assert.True(t, blocked.Blocked(), "a session that waits on a person is shown to them")
}

// 「[Fable 5.2] A change the feed does not know is not guessed at: it starts again from the core.」
func TestAChangeTheFeedDoesNotKnowIsAskedOfTheCoreWhole(t *testing.T) {
	was := followAgain
	followAgain = time.Millisecond
	t.Cleanup(func() { followAgain = was })
	f := Follow(t.Context(), Core{Socket: coreSaying(t, func(n int) []string {
		if n > 1 {
			return []string{`{"id":1,"jsonrpc":"2.0","result":{"seq":5,"terminals":[{"address":"t1","name":"a","state":"live","pid":8}]}}`}
		}
		return []string{
			`{"id":1,"jsonrpc":"2.0","result":{"seq":3,"terminals":[{"address":"t1","name":"a","state":"live","pid":7}]}}`,
			`{"jsonrpc":"2.0","method":"event","params":{"data":{"state":"anything","name":"else"},"seq":4,"terminal":"t1","type":"restarted"}}`,
		}
	})})
	terminals := heldUntil(t, f, func(ts []Terminal, err error) bool {
		one, held := named(ts, "t1")
		return err == nil && held && one.Pid == 8
	})
	one, _ := named(terminals, "t1")
	assert.Equal(t, "live", one.State)
	assert.Equal(t, "a", one.Name)
}

// 「[Opus 5.5] A feed that fell behind is told it missed events, and starts again from a」
// 「[Opus 5.5] fresh snapshot of the core.」
func TestAFeedThatMissedEventsStartsFromTheCoreWhole(t *testing.T) {
	socket := coreSaying(t, func(n int) []string {
		if n == 0 {
			return []string{
				`{"id":1,"jsonrpc":"2.0","result":{"seq":1,"terminals":[{"address":"t1","name":"before","state":"live"}]}}`,
				`{"jsonrpc":"2.0","method":"missed","params":{"seq":40}}`,
			}
		}
		return []string{`{"id":1,"jsonrpc":"2.0","result":{"seq":41,"terminals":[{"address":"t9","name":"after","state":"live"}]}}`}
	})
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	f := Follow(ctx, Core{Socket: socket})
	terminals := heldUntil(t, f, func(ts []Terminal, err error) bool { _, after := named(ts, "t9"); return err == nil && after })
	assert.Len(t, terminals, 1, "nothing of the snapshot before is kept")
}

// 「[Opus 5.5] A core that is not there is said as why the feed holds nothing, and the」
// 「[Opus 5.5] feed hears it once it is.」
func TestAFeedSaysWhyItHearsNoCoreAndFindsItAgain(t *testing.T) {
	was := followAgain
	followAgain = 50 * time.Millisecond
	t.Cleanup(func() { followAgain = was })
	dir, err := os.MkdirTemp("/tmp", "hc")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "default.sock")

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	f := Follow(ctx, Core{Socket: socket})
	heldUntil(t, f, func(_ []Terminal, err error) bool { return err != nil && err.Error() != "the core was not heard yet" })

	listener, err := net.Listen("unix", socket)
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	accepted := make(chan net.Conn, 1)
	t.Cleanup(func() {
		select {
		case conn := <-accepted:
			_ = conn.Close()
		default:
		}
	})
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		_, _ = bufio.NewReader(conn).ReadBytes('\n')
		_, _ = conn.Write([]byte(`{"id":1,"jsonrpc":"2.0","result":{"seq":1,"terminals":[{"address":"t1","name":"here","state":"live"}]}}` + "\n"))
		accepted <- conn
	}()
	heldUntil(t, f, func(ts []Terminal, err error) bool { return err == nil && len(ts) == 1 })
}

// "In terms of making a big push on the herdr-core phases work."
//
// 「[Opus 5.5] A core that answers the subscription with no terminals named is no core's」
// 「[Opus 5.5] snapshot: the feed holds nothing, and Heard asks the core.」
func TestAnAnswerNamingNoTerminalsIsNoSnapshot(t *testing.T) {
	core := (&agentsCore{terminals: []Terminal{agent("qntx-a", "idle", 1)}}).serve(t)
	f := FeedOf(core)
	time.Sleep(200 * time.Millisecond)
	_, err := f.Terminals()
	require.Error(t, err, "an empty answer was taken for a snapshot")
	heard, err := core.Heard(context.Background())
	require.NoError(t, err)
	require.Len(t, heard, 1)
	assert.Equal(t, "qntx-a", heard[0].Name)
	assert.Same(t, f, FeedOf(core), "one core is followed on one feed")
}

// 「[Opus 5.5] A terminal by its name is the live one of that name, or the last started.」
func TestATerminalByItsNameIsTheLiveOneOrTheLast(t *testing.T) {
	socket := coreSaying(t, func(int) []string {
		return []string{`{"id":1,"jsonrpc":"2.0","result":{"seq":1,"terminals":[` +
			`{"address":"t1","name":"qntx-s","state":"finished","created_ms":1},` +
			`{"address":"t2","name":"qntx-s","state":"live","created_ms":2},` +
			`{"address":"t3","name":"qntx-s","state":"finished","created_ms":3},` +
			`{"address":"t4","name":"qntx-gone","state":"finished","created_ms":4},` +
			`{"address":"t5","name":"qntx-gone","state":"finished","created_ms":5}]}}`}
	})
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	f := Follow(ctx, Core{Socket: socket})
	heldUntil(t, f, func(ts []Terminal, err error) bool { return err == nil && len(ts) == 5 })
	live, held, err := f.Terminal("qntx-s")
	require.NoError(t, err)
	require.True(t, held)
	assert.Equal(t, "t2", live.Address)
	last, held, err := f.Terminal("qntx-gone")
	require.NoError(t, err)
	require.True(t, held)
	assert.Equal(t, "t5", last.Address)
	_, held, err = f.Terminal("qntx-never")
	require.NoError(t, err)
	assert.False(t, held)
}

// 「[Opus 5.5] What hc says when it cannot follow a core is the feed's error, in hc's own words.」
func TestWhatHCSaysWhenItLosesTheCoreIsTheFeedsError(t *testing.T) {
	hc := filepath.Join(t.TempDir(), "hc")
	require.NoError(t, os.WriteFile(hc, []byte("#!/bin/sh\nread -r line\necho 'hc: no core listens at /x/default.sock' >&2\nexit 1\n"), 0o700))
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	f := Follow(ctx, Core{HC: hc})
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, err := f.Terminals()
		if err != nil && strings.Contains(err.Error(), "hc: no core listens at /x/default.sock") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the feed says %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
