package server

import (
	"os"
	"time"

	errors "github.com/teranos/sacred-error"
)

// "make sure QNTX can boot under a minute"
//
// "Software needs to be more lean, more based on what is actually happening."
//
// 「[Opus 5.6] Every open of a sqlite store read all of it before the node answered anybody. On T」
// 「[Opus 5.6] that was 11 min 3 s for 600 MB on 2026-12-23, and mycelia restarts T for every version.」
// 「[Opus 5.6] Damage found is said in the log either way, so nothing waits for it.」

// 「[Opus 5.6] IntegrityChecker is a store that can read itself whole and say what is」
// 「[Opus 5.6] damaged: the one line "ok" when nothing is.」
type IntegrityChecker interface {
	IntegrityCheck() ([]string, error)
}

// 「[Opus 5.6] integrityEvery is how long a check that found nothing stands.」
const integrityEvery = 7 * 24 * time.Hour

// 「[Opus 5.6] SetIntegrityChecker sets the store the running node checks.」
func (s *QNTXServer) SetIntegrityChecker(c IntegrityChecker) {
	s.integrityChecker = c
}

// 「[Opus 5.6] integrityFile is the file whose time is when the store was last found whole.」
func integrityFile(dbPath string) string { return dbPath + ".whole" }

// 「[Opus 5.6] integrityDueIn is how long until the store is checked again: now for one」
// 「[Opus 5.6] never found whole.」
func integrityDueIn(dbPath string, now time.Time) (time.Duration, error) {
	info, err := os.Stat(integrityFile(dbPath))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, errors.Wrap(err, "when the store was last found whole could not be read")
	}
	return max(0, info.ModTime().Add(integrityEvery).Sub(now)), nil
}

// 「[Opus 5.6] keepCheckingIntegrity checks the store beside the running node, and again」
// 「[Opus 5.6] each integrityEvery. The node's stop does not wait for it: closing the store」
// 「[Opus 5.6] ends the read, and the next start checks anew.」
func (s *QNTXServer) keepCheckingIntegrity() {
	for {
		due, err := integrityDueIn(s.dbPath, time.Now())
		if err != nil {
			s.logger.Errorw("The store is checked now", "error", err, "db_path", s.dbPath)
		}
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(due):
		}
		if !s.checkIntegrity() {
			// 「[Opus 5.6] Said in the log. It is not read again and again for the same answer.」
			select {
			case <-s.ctx.Done():
				return
			case <-time.After(integrityEvery):
			}
		}
	}
}

// 「[Opus 5.6] checkIntegrity runs one check, says what it found, and answers whether the」
// 「[Opus 5.6] store was found whole and that is written down.」
func (s *QNTXServer) checkIntegrity() bool {
	start := time.Now()
	lines, err := s.integrityChecker.IntegrityCheck()
	took := time.Since(start)
	switch {
	case err != nil && s.ctx.Err() != nil:
		s.logger.Infow("SQLite integrity check ended with the node, the next start runs it",
			"error", err, "db_path", s.dbPath, "took_ms", took.Milliseconds())
		return false
	case err != nil:
		s.logger.Errorw("SQLite integrity check failed to execute",
			"error", err, "db_path", s.dbPath, "took_ms", took.Milliseconds())
		return false
	case len(lines) != 1 || lines[0] != "ok":
		s.logger.Errorw("SQLite integrity check detected corruption — database may be damaged",
			"db_path", s.dbPath, "integrity_lines", lines, "took_ms", took.Milliseconds())
		return false
	}
	s.logger.Infow("SQLite integrity check passed", "db_path", s.dbPath, "took_ms", took.Milliseconds())
	if err := os.WriteFile(integrityFile(s.dbPath), []byte(time.Now().Format(time.RFC3339)+"\n"), 0o644); err != nil {
		s.logger.Errorw("That the store was found whole is not written down, so the next start checks it again",
			"error", err, "db_path", s.dbPath)
		return false
	}
	return true
}
