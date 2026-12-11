package claudecode

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	errors "github.com/teranos/sacred-error"
)

// A turn's stream is a file under the agent's home, not a pipe to the node: the
// node hosts the process, it starts it, resumes it and stops it (ADR-048), and
// a node that stops is not the turn stopping. What Claude Code printed waits in
// the file for whichever node process reads it next.

// streamExt is what a turn's stream is named with, beside its .pid, .read and
// .err.
const streamExt = ".stream"

// followEvery is how often a stream that has nothing new is read again.
const followEvery = 200 * time.Millisecond

// Turn is a turn whose stream is still to be read to its end.
type Turn struct {
	// Session is the session it runs in.
	Session string
	// Stream is the file Claude Code prints to.
	Stream string
	// Started is when the node started it.
	Started time.Time
}

// turnsDir is where a home keeps the streams of its turns.
func turnsDir(home string) string { return filepath.Join(home, "turns") }

// newStream names the stream of a turn in session starting now.
func newStream(home, session string) string {
	return filepath.Join(turnsDir(home), session+"."+strconv.FormatInt(time.Now().UnixNano(), 10)+streamExt)
}

// Pending is every turn under home whose stream was not read to its end, oldest
// first: a node that stopped while they ran left them.
func Pending(home string) ([]Turn, error) {
	streams, err := filepath.Glob(filepath.Join(turnsDir(home), "*"+streamExt))
	if err != nil {
		return nil, errors.Wrapf(err, "the turns under %s did not list", home)
	}
	slices.Sort(streams)
	turns := make([]Turn, 0, len(streams))
	for _, stream := range streams {
		name := strings.TrimSuffix(filepath.Base(stream), streamExt)
		session, started, cut := strings.Cut(name, ".")
		if !cut {
			return nil, errors.Newf("%s names no session and start", stream)
		}
		nanos, err := strconv.ParseInt(started, 10, 64)
		if err != nil {
			return nil, errors.Wrapf(err, "%s names no start", stream)
		}
		turns = append(turns, Turn{Session: session, Stream: stream, Started: time.Unix(0, nanos)})
	}
	return turns, nil
}

// Follow reads the turn's stream from where it was last read to its result,
// handing each message to each. A process that is gone with no result is an
// error carrying what it wrote to stderr. A ctx done stops the reading and not
// the process: what it prints waits for the next Follow.
func (t Turn) Follow(ctx context.Context, each func(Message)) (Answer, error) {
	return follow(ctx, t.Stream, func() bool { return pidRuns(t.Stream) }, each)
}

// Interrupt stops the turn printing to the stream named name under home, the
// way a person stops it: an interrupt, to its process group when it leads one
// of its own. What it printed until then stays in the stream, and whoever
// follows it reads it ending unanswered. A turn already gone is no error.
func Interrupt(home, name string) error {
	stream := filepath.Join(turnsDir(home), name)
	// 「[Opus 5.5] A turn said in a session in herdr-core is stopped by herdr-core's stop key:」
	// 「[Opus 5.5] signalled, the session itself ended, and the turn with no_result.」
	if turn, said, err := saidInSession(stream); err != nil {
		return err
	} else if said {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := hcCall(ctx, turn.Socket, "terminal.interrupt", map[string]any{"terminal": turn.Terminal}, nil); err != nil {
			return errors.Wrapf(err, "the turn in session %s in herdr-core was not interrupted", turn.Terminal)
		}
		return nil
	}
	held, err := os.ReadFile(stream + ".pid")
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return errors.Wrapf(err, "the pid of the turn printing to %s did not read", stream)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(held)))
	if err != nil {
		return errors.Wrapf(err, "%s.pid holds no pid", stream)
	}
	to := pid
	if group, err := syscall.Getpgid(pid); err == nil && group == pid {
		to = -pid
	}
	if err := syscall.Kill(to, syscall.SIGINT); err != nil && !errors.Is(err, syscall.ESRCH) {
		return errors.Wrapf(err, "the turn printing to %s, process %d, was not interrupted", stream, pid)
	}
	return nil
}

// 「[Opus 5.5] saidInSession is the session in herdr-core the turn printing to stream was」
// 「[Opus 5.5] said in, from its first line; false for a turn Claude Code prints itself, or」
// 「[Opus 5.5] a stream already gone.」
func saidInSession(stream string) (inSession, bool, error) {
	file, err := os.Open(stream)
	if os.IsNotExist(err) {
		return inSession{}, false, nil
	}
	if err != nil {
		return inSession{}, false, errors.Wrapf(err, "the stream %s did not open", stream)
	}
	defer file.Close()
	first, err := bufio.NewReaderSize(file, 1<<16).ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return inSession{}, false, errors.Wrapf(err, "the stream %s did not read", stream)
	}
	var m Message
	if json.Unmarshal(first, &m) != nil || m.Type != sessionType || m.Subtype != sessionSubtype {
		return inSession{}, false, nil
	}
	var turn inSession
	if err := json.Unmarshal([]byte(m.Result), &turn); err != nil {
		return inSession{}, false, errors.Wrapf(err, "the stream %s names no session in herdr-core it was said in", stream)
	}
	return turn, true, nil
}

// pidRuns is whether the process the stream names is still there.
func pidRuns(stream string) bool {
	held, err := os.ReadFile(stream + ".pid")
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(held)))
	if err != nil {
		return false
	}
	err = syscall.Kill(pid, syscall.Signal(0))
	return err == nil
}

// follow reads stream from its .read mark until runs says the process is gone
// and nothing more is in it, and answers with the last result. A resumed session
// answers what was queued before what was said, each with a result of its own:
// the first result is not the turn's answer.
//
// "i actually think the node agent got it, i can see it now. but weirdly enough, it did not respond"
func follow(ctx context.Context, stream string, runs func() bool, each func(Message)) (answered Answer, err error) {
	file, err := os.Open(stream)
	if err != nil {
		return Answer{}, errors.Wrapf(err, "the stream %s did not open", stream)
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			err = errors.WithSecondaryError(errors.Wrapf(closeErr, "the stream %s did not close", stream), err)
		}
	}()
	read, err := readMark(stream)
	if err != nil {
		return Answer{}, err
	}
	at, err := file.Seek(read, io.SeekStart)
	if err != nil {
		return Answer{}, errors.Wrapf(err, "the stream %s did not seek to %d, and is at %d", stream, read, at)
	}

	var answer Answer
	resulted, gone := false, false
	lines := bufio.NewReader(file)
	var partial []byte
	for {
		line, readErr := lines.ReadBytes('\n')
		partial = append(partial, line...)
		if readErr == nil {
			var m Message
			// A line that is not a message is nothing the stream promised.
			if unmarshalErr := json.Unmarshal(partial, &m); unmarshalErr == nil {
				// A turn said in a session in herdr-core is read on from the
				// session, from wherever a node last read it.
				if m.Type == sessionType && m.Subtype == sessionSubtype {
					var turn inSession
					if err := json.Unmarshal([]byte(m.Result), &turn); err != nil {
						return Answer{}, errors.Wrapf(err, "the stream %s names no session in herdr-core it was said in", stream)
					}
					return followSession(ctx, stream, turn, each)
				}
				// Every result is taken in: the last one is the answer.
				if answerFrom(&answer, m) {
					resulted = true
				}
				each(m)
			}
			read += int64(len(partial))
			partial = []byte{}
			if err := os.WriteFile(stream+".read", []byte(strconv.FormatInt(read, 10)), 0o600); err != nil {
				return Answer{}, errors.Wrapf(err, "how far %s was read was not kept", stream)
			}
			continue
		}
		if !errors.Is(readErr, io.EOF) {
			return Answer{}, errors.Wrapf(readErr, "the stream %s did not read", stream)
		}
		if gone {
			if resulted {
				return answer, ended(stream)
			}
			return Answer{}, endedUnanswered(stream)
		}
		// Gone is read once more: what it printed before it went is in the file.
		gone = !runs()
		select {
		case <-ctx.Done():
			// The node stopping is no reason to drop a result already read: it is
			// the answer as far as the stream went.
			if resulted {
				return answer, ended(stream)
			}
			return Answer{}, errors.Wrapf(ctx.Err(), "the stream %s was left to be read on", stream)
		case <-time.After(followEvery):
		}
	}
}

// Tail reads stream from mark on as a second reader: the turn's own follow
// keeps the .read mark, and this moves nothing. Each whole line is handed to
// each with where it ends.
func Tail(ctx context.Context, stream string, mark int64, each func(line []byte, end int64)) (end int64, live bool, err error) {
	// It returns at the result, when the process is gone and nothing more is
	// in the file, or when ctx is done; live is whether the process still
	// printed when it returned.
	file, err := os.Open(stream)
	if err != nil {
		return mark, false, errors.Wrapf(err, "the stream %s did not open", stream)
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			err = errors.WithSecondaryError(errors.Wrapf(closeErr, "the stream %s did not close", stream), err)
		}
	}()
	if at, err := file.Seek(mark, io.SeekStart); err != nil {
		return mark, false, errors.Wrapf(err, "the stream %s did not seek to %d, and is at %d", stream, mark, at)
	}
	end = mark
	lines := bufio.NewReader(file)
	var partial []byte
	gone := false
	for {
		line, readErr := lines.ReadBytes('\n')
		partial = append(partial, line...)
		if readErr == nil {
			end += int64(len(partial))
			var m Message
			if json.Unmarshal(partial, &m) == nil {
				each(partial, end)
				if m.Type == "result" {
					return end, false, nil
				}
			}
			partial = []byte{}
			continue
		}
		if !errors.Is(readErr, io.EOF) {
			return end, pidRuns(stream), errors.Wrapf(readErr, "the stream %s did not read", stream)
		}
		if gone {
			return end, false, nil
		}
		gone = !pidRuns(stream)
		select {
		case <-ctx.Done():
			return end, !gone, nil
		case <-time.After(followEvery):
		}
	}
}

// answerFrom takes into answer what m says of how the run went, and whether m
// is its result.
func answerFrom(answer *Answer, m Message) bool {
	switch m.Type {
	case "system":
		if m.Subtype == "init" {
			answer.Model, answer.Version = m.Model, m.Version
		}
	case "result":
		answer.Text, answer.IsError, answer.Subtype = m.Result, m.IsError, m.Subtype
		answer.Session, answer.CostUSD = m.SessionID, m.CostUSD
		answer.Took = time.Duration(m.TookMS) * time.Millisecond
		for _, denial := range m.Denials {
			if !slices.Contains(answer.Denied, denial.Tool) {
				answer.Denied = append(answer.Denied, denial.Tool)
			}
		}
		return true
	}
	return false
}

// readMark is how far stream was read, and the start when it was not read yet.
func readMark(stream string) (int64, error) {
	held, err := os.ReadFile(stream + ".read")
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, errors.Wrapf(err, "how far %s was read did not read", stream)
	}
	read, err := strconv.ParseInt(strings.TrimSpace(string(held)), 10, 64)
	return read, errors.Wrapf(err, "how far %s was read is not a number", stream)
}

// endedUnanswered is a process gone with no result, in its stderr's words.
func endedUnanswered(stream string) error {
	said, err := os.ReadFile(stream + ".err")
	if err != nil {
		return errors.Wrapf(err, "Claude Code ended with no result, and what it said on stderr did not read")
	}
	kept := strings.TrimSpace(string(said))
	if len(kept) > stderrKept {
		kept = kept[len(kept)-stderrKept:]
	}
	return errors.WithSecondaryError(errors.Newf("Claude Code ended with no result, saying: %s", kept), ended(stream))
}

// ended removes a stream read to its end, and what was kept beside it.
func ended(stream string) error {
	for _, path := range []string{stream, stream + ".read", stream + ".pid", stream + ".err", stream + ".hc"} {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return errors.Wrapf(err, "%s was read to its end and was not removed", path)
		}
	}
	return nil
}
