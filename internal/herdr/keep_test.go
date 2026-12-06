package herdr

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestACoreThatListensIsKeptAsItIs(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "hc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	t.Setenv("XDG_STATE_HOME", "")
	socket := Socket(home)
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	started, err := Keep(context.Background(), filepath.Join(home, "no-such-herdr-core"), home)
	if err != nil || started {
		t.Fatalf("a listening core was not kept as it is: started %v, %v", started, err)
	}
}

func TestNoCoreListensWhereNoneWasStarted(t *testing.T) {
	if Serving(filepath.Join(t.TempDir(), "default.sock")) {
		t.Fatal("a socket nobody listens at was said to serve")
	}
}

func TestTheSocketIsWhereHerdrCoreKeepsItsState(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "")
	if got := Socket("/root"); got != "/root/.local/state/herdr-core/default/default.sock" {
		t.Errorf("the socket is %s", got)
	}
	t.Setenv("XDG_STATE_HOME", "/var/state")
	if got := Socket("/root"); got != "/var/state/herdr-core/default/default.sock" {
		t.Errorf("the socket is %s", got)
	}
}
