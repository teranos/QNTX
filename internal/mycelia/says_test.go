package mycelia

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 「[Opus 5.6] doorsIn is the two doors of a machine of one test's own. A socket's place is short, so」
// 「[Opus 5.6] it is not under the test's own folder.」
func doorsIn(t *testing.T) []string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ug")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return []string{filepath.Join(dir, "own.sock"), filepath.Join(dir, "system.sock")}
}

// 「[Opus 5.6] answers stands behind door as mycelia does: whoever calls is told said, and let go.」
func answers(t *testing.T, door, said string) {
	t.Helper()
	listener, err := net.Listen("unix", door)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_, _ = conn.Write([]byte(said))
			_ = conn.Close()
		}
	}()
}

// 「[Opus 5.6] left is a door whose mycelia is gone, and that still stands there.」
func left(t *testing.T, door string) {
	t.Helper()
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: door, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	listener.SetUnlinkOnClose(false)
	_ = listener.Close()
}

const ready = `{"says":"I am ready for work","at":7}`

func TestTheMachineIsAskedAtItsOwnMycelia(t *testing.T) {
	doors := doorsIn(t)
	answers(t, doors[0], "200\n"+ready+"\n")
	answers(t, doors[1], "200\n{\"says\":\"another's\"}\n")
	if said, err := Says(context.Background(), doors); err != nil || string(said) != ready {
		t.Errorf("the machine says %s, %v", said, err)
	}
}

// 「[Opus 5.6] T's node runs as a user of its own, and T's mycelia is the system's.」
func TestTheMachineIsAskedAtTheSystemsMycelia(t *testing.T) {
	doors := doorsIn(t)
	answers(t, doors[1], "200\n"+ready+"\n")
	if said, err := Says(context.Background(), doors); err != nil || string(said) != ready {
		t.Errorf("the machine says %s, %v", said, err)
	}
	left(t, doors[0])
	if said, err := Says(context.Background(), doors); err != nil || string(said) != ready {
		t.Errorf("past a door nobody stands behind, the machine says %s, %v", said, err)
	}
}

func TestAMachineWithNoMyceliaSaysNothing(t *testing.T) {
	if said, err := Says(context.Background(), doorsIn(t)); err != nil || said != nil {
		t.Errorf("the machine says %s, %v, want nothing and no error", said, err)
	}
}

// 「[Opus 5.6] mycelia puts itself, and its door is refused until the new one is moved onto it (says.d」
// 「[Opus 5.6] openAt).」
func TestAMyceliaThatStartsAgainIsWaitedFor(t *testing.T) {
	doors := doorsIn(t)
	left(t, doors[0])
	next := doors[0] + ".next"
	answers(t, next, "200\n"+ready+"\n")
	moved := make(chan error, 1)
	go func() {
		time.Sleep(300 * time.Millisecond)
		moved <- os.Rename(next, doors[0])
	}()
	said, err := Says(context.Background(), doors)
	if moveErr := <-moved; moveErr != nil {
		t.Fatal(moveErr)
	}
	if err != nil || string(said) != ready {
		t.Errorf("the machine says %s, %v", said, err)
	}
}

func TestWhatTheMachineDidNotSayIsSaid(t *testing.T) {
	doors := doorsIn(t)
	left(t, doors[0])
	if _, err := Says(context.Background(), doors); err == nil || !strings.Contains(err.Error(), "was not reached") {
		t.Errorf("a mycelia that is gone was taken as saying something: %v", err)
	}
	_ = os.Remove(doors[0])
	answers(t, doors[0], "0\nmycelia has not read the machine yet\n")
	if _, err := Says(context.Background(), doors); err == nil || !strings.Contains(err.Error(), "has not read the machine yet") {
		t.Errorf("mycelia's own words were not said: %v", err)
	}
}

func TestTheDoorsOfANode(t *testing.T) {
	doors := Doors("/var/lib/qntx")
	if len(doors) != 2 || doors[0] != "/var/lib/qntx/.local/state/ug/says.sock" || doors[1] != "/run/mycelia/says.sock" {
		t.Errorf("a node asks at %v", doors)
	}
}
