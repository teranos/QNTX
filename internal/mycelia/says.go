package mycelia

// "why should we keep each node up to date about its Mycelia readings all the time? cant it be asked when needed? like for github actions distribution?"
// "nodes ask their own mycelia, and mycelia stops writing its readings and their history to etcd"

import (
	"context"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	errors "github.com/teranos/sacred-error"
)

const (
	// 「[Opus 5.6] saysOfSystem is the door of a mycelia that is the system's own, as T's is」
	// 「[Opus 5.6] (Ground-Institute/mycelia says.d OF_SYSTEM).」
	saysOfSystem = "/run/mycelia/says.sock"
	// 「[Opus 5.6] saysWithin is how long a node waits for its mycelia's answer.」
	saysWithin = 10 * time.Second
	// 「[Opus 5.6] saysAgainFor is how long a door nobody stands behind is knocked at again: mycelia puts」
	// 「[Opus 5.6] itself, and starts again as the new one in the same process.」
	saysAgainFor   = 2 * time.Second
	saysAgainEvery = 100 * time.Millisecond
	// 「[Opus 5.6] saysMost is more than a reading is long.」
	saysMost = 1 << 16
)

// 「[Opus 5.6] Doors is where a node whose user lives at home asks what its machine says: at that」
// 「[Opus 5.6] user's own mycelia, and else at the system's.」
func Doors(home string) []string {
	return []string{filepath.Join(home, ".local", "state", "ug", "says.sock"), saysOfSystem}
}

// 「[Opus 5.6] DoorsOfNode is the doors of the user the node runs as.」
func DoorsOfNode() ([]string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, errors.Wrap(err, "whose mycelia to ask what the machine says did not read")
	}
	return Doors(home), nil
}

// 「[Opus 5.6] Says is what the first of doors that answers says of the machine: its reading, as JSON.」
// 「[Opus 5.6] Nothing, and no error, where none of the doors is there: the machine has no mycelia.」
func Says(ctx context.Context, doors []string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, saysWithin)
	defer cancel()
	from := time.Now()
	for {
		var first error
		refused := false
		for _, door := range doors {
			reading, err := saysAt(ctx, door)
			if err == nil {
				return reading, nil
			}
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			refused = refused || errors.Is(err, syscall.ECONNREFUSED)
			if first == nil {
				first = err
			}
		}
		if !refused || time.Since(from) >= saysAgainFor {
			return nil, first
		}
		select {
		case <-ctx.Done():
			return nil, first
		case <-time.After(saysAgainEvery):
		}
	}
}

// 「[Opus 5.6] saysAt reads one door to its end. Nothing is said to it: the door hears nothing.」
func saysAt(ctx context.Context, door string) ([]byte, error) {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", door)
	if err != nil {
		return nil, errors.Wrapf(err, "mycelia at %s was not reached for what the machine says", door)
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	answer, err := io.ReadAll(io.LimitReader(conn, saysMost))
	if err != nil {
		return nil, errors.Wrapf(err, "mycelia at %s did not say what the machine says", door)
	}
	code, said, _ := strings.Cut(string(answer), "\n")
	said = strings.TrimSpace(said)
	if code != "200" || said == "" {
		return nil, errors.Newf("mycelia at %s said nothing of the machine: %s", door, strings.TrimSpace(string(answer)))
	}
	return []byte(said), nil
}
