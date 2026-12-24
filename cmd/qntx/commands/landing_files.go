package commands

import (
	"os"
	"path/filepath"
	"time"

	"github.com/teranos/QNTX/internal/slug"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.5] sendInterval is how long a landing file holding less than a file's worth」
// 「[Opus 5.5] (storage.SendBatch) waits before it sends what it holds to the record, and」
// 「[Opus 5.5] so the most a lost host loses. A crashed process loses nothing: the rows」
// 「[Opus 5.5] wait in the landing file for the next send.」
//
// "let's go for 6h"
// "i dont think i put real thought into it back then"
const sendInterval = 6 * time.Hour

// "make sure QNTX can boot under a minute"
//
// 「[Opus 5.6] compactAfterOpen is how long a namespace is open before its record is compacted for what」
// 「[Opus 5.6] was sent as it closed and opened. A node restarted within it was not kept from stopping by」
// 「[Opus 5.6] a compaction, and a namespace rests only after an hour (server.namespace_idle).」
var compactAfterOpen = 10 * time.Minute

// landingPath is where a namespace's landing file is: beside the operational
// db, under namespaces/, named by the slug (ADR-037).
func landingPath(dbPath, name string) string {
	return filepath.Join(filepath.Dir(dbPath), "namespaces", slug.Of(name)+".db")
}

// removeLanding removes a namespace's landing file and everything kept beside
// it. A file that is not there is already what this asks for.
func removeLanding(dbPath, name string) error {
	path := landingPath(dbPath, name)
	flights, err := filepath.Glob(path + ".flight.*")
	if err != nil {
		return errors.Wrapf(err, "failed to list the flight records beside %s", path)
	}
	kept := []string{path, path + "-wal", path + "-shm", path + ".taken-in", path + ".sent", path + ".sent.next", path + ".files", path + ".files.next"}
	for _, file := range append(kept, flights...) {
		if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
			return errors.Wrapf(err, "failed to remove %s", file)
		}
	}
	return nil
}
