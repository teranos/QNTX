package server

import (
	"bufio"
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/teranos/QNTX/internal/herdr"
)

// "And make a start on Phase four"
//
// 「[Opus 5.5] The node hears an agent's session begin to wait on a person from the core's」
// 「[Opus 5.5] feed, and tells what waits on ROOT at once: not a session that only works,」
// 「[Opus 5.5] and not a terminal of no agent's.」
func TestASessionThatBeginsToWaitIsToldAsTheCoreSaysIt(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "hc")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "default.sock")
	listener, err := net.Listen("unix", socket)
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	say := make(chan string, 8)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = bufio.NewReader(conn).ReadBytes('\n')
		for line := range say {
			if _, err := conn.Write([]byte(line + "\n")); err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() { close(say) })

	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	s := &QNTXServer{ctx: ctx}
	s.followCore(herdr.Core{Socket: socket})
	told := s.coreFeeds.told()
	quiet := func(why string) {
		select {
		case <-told:
			t.Fatal(why)
		case <-time.After(300 * time.Millisecond):
		}
	}

	say <- `{"id":1,"jsonrpc":"2.0","result":{"seq":1,"terminals":[{"address":"t1","name":"qntx-s1","state":"live","labels":{"qntx-session":"s-1"},"status":{"state":"idle"},"status_ms":5},{"address":"t2","name":"a-shell","state":"live","status":{"state":"idle"},"status_ms":5}]}}`
	quiet("nothing waits on a person yet")
	say <- `{"jsonrpc":"2.0","method":"event","params":{"data":{"status":{"state":"working"},"status_ms":6},"seq":2,"terminal":"t1","type":"status"}}`
	say <- `{"jsonrpc":"2.0","method":"event","params":{"data":{"status":{"state":"blocked","kind":"permission"},"status_ms":7},"seq":3,"terminal":"t2","type":"status"}}`
	quiet("a session that works, and a shell that waits, are no agent's session waiting")
	say <- `{"jsonrpc":"2.0","method":"event","params":{"data":{"status":{"state":"blocked","kind":"permission","msg":"Bash wants to run git push"},"status_ms":8},"seq":4,"terminal":"t1","type":"status"}}`
	select {
	case <-told:
	case <-time.After(5 * time.Second):
		t.Fatal("the session that began to wait was not told")
	}

	s.coreFeeds.Lock()
	feed := s.coreFeeds.held[0].feed
	s.coreFeeds.Unlock()
	terminals, err := feed.Terminals()
	require.NoError(t, err)
	blocked := blockedIn(terminals, herdr.Core{Socket: socket}, true)
	require.Len(t, blocked, 1)
	assert.Equal(t, "qntx-s1", blocked[0].Name)
	shown := sessionShown(blocked[0])
	assert.Equal(t, "An agent waits on you", shown.Says)
	assert.Equal(t, "permission: Bash wants to run git push", shown.Preview)
}
