//go:build cgo && rustduckdb && !quickdev

package commands

import (
	"github.com/teranos/QNTX/internal/entra"
	"github.com/teranos/QNTX/server/namespaces"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] azureNode is this node at Azure: the managed identity it is there, and how it」
// 「[Opus 5.6] proves itself, which the server says once it is made.」
type azureNode struct {
	tenant, client string
	proves         func() entra.Proves
}

// 「[Opus 5.6] SetIdentityToken gives the node's records the way it says who it is.」
func (h *parquetHandles) SetIdentityToken(proves func(audience string) (string, error)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.proves = proves
}

// 「[Opus 5.6] LogsInAs is who the node is to a record it logs in to, at Azure and at Google.」
func (h *parquetHandles) LogsInAs(node namespaces.Node) {
	h.SetIdentityToken(node.IdentityToken)
	h.SetGoogle(node.GoogleRecordToken)
}

func (h *parquetHandles) identityToken() entra.Proves {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.proves
}

// 「[Opus 5.6] pausingRecord is a record that sleeps between sends, and is slow to wake or,」
// 「[Opus 5.6] its month spent, does not. Its namespace opens without it.」
type pausingRecord interface{ pauses() }

// 「[Opus 5.6] waitsForItsRecord says whether a namespace opens without reaching its record:」
// 「[Opus 5.6] the record pauses, and the landing file is known to hold all of it.」
func waitsForItsRecord(landing *landed, record record) (bool, error) {
	if _, pausing := record.(pausingRecord); !pausing {
		return false, nil
	}
	held, err := landing.files.Read()
	return len(held) > 0, err
}

// 「[Opus 5.6] tellsTheSender counts what the landing file holds past its send mark, and」
// 「[Opus 5.6] tells the sender when that is anything, so it is sent once the namespace is」
// 「[Opus 5.6] open rather than before.」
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
