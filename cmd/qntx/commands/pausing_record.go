//go:build cgo && rustduckdb && !quickdev

package commands

import (
	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/internal/entra"
	errors "github.com/teranos/sacred-error"
)

// azureNode is this node at Azure: the managed identity it is there, and how it
// proves itself, which the server says once it is made.
type azureNode struct {
	tenant, client string
	proves         func() entra.Proves
}

// SetIdentityToken gives the node's records the way it says who it is.
func (h *parquetHandles) SetIdentityToken(proves func(audience string) (string, error)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.proves = proves
}

func (h *parquetHandles) identityToken() entra.Proves {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.proves
}

// pausingRecord is a record that sleeps between sends, and is slow to wake or,
// its month spent, does not. Its namespace opens without it.
type pausingRecord interface{ pauses() }

// waitsForItsRecord says whether a namespace opens without reaching its record:
// the record pauses, and the landing file is known to hold all of it.
func waitsForItsRecord(landing *landed, record record, takenIn storage.Mark) (bool, error) {
	if _, pausing := record.(pausingRecord); !pausing {
		return false, nil
	}
	held, err := landing.files.Read()
	if err != nil || len(held) == 0 {
		return false, err
	}
	_, marked, err := takenIn.Read()
	return marked, err
}

// tellsTheSender counts what the landing file holds past its send mark, and
// tells the sender when that is anything, so it is sent once the namespace is
// open rather than before.
func (l *landed) tellsTheSender(last string) error {
	var waiting int64
	if err := l.db.QueryRow("SELECT COUNT(*) FROM attestations WHERE rowid > (SELECT rowid FROM attestations WHERE id = ?)", last).Scan(&waiting); err != nil {
		return errors.Wrapf(err, "the landing file of %s did not count what waits past %s", l.name, last)
	}
	l.unsent.Store(waiting)
	if waiting == 0 {
		return nil
	}
	select {
	case l.filled <- struct{}{}:
	default:
	}
	return nil
}
