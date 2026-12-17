package claudecode

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v3/process"
	"github.com/teranos/QNTX/internal/herdr"
	errors "github.com/teranos/sacred-error"
)

// 「[Fable 5.2] A Claude Code goes on in another session than it was started in when it is」
// 「[Fable 5.2] told /clear, and what is said from then on is written down there: the Node」
// 「[Fable 5.2] Agent on q was told it on 2026-12-17 15:44:53, answered three things after it,」
// 「[Fable 5.2] and each turn ended empty, read from the session before. Which one it is in」
// 「[Fable 5.2] is Claude Code's to say, in sessions/<pid>.json.」

// 「[Fable 5.2] SessionLabel is the label a terminal keeps of the session its Claude Code is in.」
const SessionLabel = "qntx-session"

// 「[Fable 5.2] goesOnQuiet is how long a session gone on in is quiet before its turn is」
// 「[Fable 5.2] over, where nothing answered: a /clear is no turn of the model's.」
var goesOnQuiet = 2 * time.Second

// 「[Fable 5.2] sessionNow is the session the Claude Code running as pid, or started by it,」
// 「[Fable 5.2] is in, as it writes it down under config; empty where it wrote none.」
func sessionNow(config string, pid int) (string, error) {
	if pid <= 0 {
		return "", nil
	}
	dir := filepath.Join(config, "sessions")
	session, err := sessionOf(dir, pid)
	if err != nil || session != "" {
		return session, err
	}
	// 「[Fable 5.2] In the agents' core the terminal's process is sudo, and Claude Code its child.」
	held, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return "", errors.Wrapf(err, "the sessions under %s did not list", dir)
	}
	for _, path := range held {
		child, err := strconv.Atoi(strings.TrimSuffix(filepath.Base(path), ".json"))
		if err == nil && startedBy(child, pid) {
			return sessionOf(dir, child)
		}
	}
	return "", nil
}

// 「[Fable 5.2] sessionOf is the session pid.json in dir names. Claude Code writes it again」
// 「[Fable 5.2] while it runs, so one read half-written is read again.」
func sessionOf(dir string, pid int) (string, error) {
	path := filepath.Join(dir, strconv.Itoa(pid)+".json")
	for tries := 1; ; tries++ {
		raw, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			return "", nil
		}
		if err != nil {
			return "", errors.Wrapf(err, "%s did not read", path)
		}
		var is struct {
			SessionID string `json:"sessionId"`
		}
		if err = json.Unmarshal(raw, &is); err == nil {
			return is.SessionID, nil
		}
		if tries == 5 {
			return "", errors.Wrapf(err, "%s is not JSON", path)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// 「[Fable 5.2] startedBy is whether pid was started by the process by, or by one it started.」
func startedBy(pid, by int) bool {
	for range 16 {
		is, err := process.NewProcess(int32(pid))
		if err != nil {
			return false
		}
		parent, err := is.Ppid()
		if err != nil || parent <= 1 {
			return false
		}
		if int(parent) == by {
			return true
		}
		pid = int(parent)
	}
	return false
}

// 「[Fable 5.2] terminalOf is the terminal session is in: the one named after it, or, for a」
// 「[Fable 5.2] session gone on in, the one labelled with it. Not live, the name is the one it」
// 「[Fable 5.2] is started under.」
func terminalOf(ctx context.Context, core herdr.Core, session string) (name string, term hcTerminal, live bool, err error) {
	name = terminalName(session)
	if term, live, err = hcGet(ctx, core, name); err != nil || live {
		return name, term, live, err
	}
	held, err := core.Terminals(ctx)
	if err != nil {
		return name, term, false, err
	}
	for _, one := range held {
		if one.State == "live" && one.Labels[SessionLabel] == session {
			return one.Name, one, true, nil
		}
	}
	return name, term, false, nil
}

// 「[Fable 5.2] labelSession labels the terminal with the session its Claude Code is in, which」
// 「[Fable 5.2] is how it is found from then on.」
func labelSession(ctx context.Context, core herdr.Core, terminal, session string) error {
	label := map[string]any{"terminal": terminal, "labels": map[string]string{SessionLabel: session}}
	return errors.Wrapf(core.Call(ctx, "terminal.label", label, nil), "the terminal %s was not labelled with the session %s it went on in", terminal, session)
}

// 「[Fable 5.2] sessionCore is the herdr-core a turn apart is said in. The node's own is asked」
// 「[Fable 5.2] through hc, which wakes one that stopped.」
func (s Said) sessionCore() (herdr.Core, error) {
	if !s.Agents {
		return herdr.Core{HC: s.Herdr, Session: s.HerdrSession}, nil
	}
	if !herdr.AgentsServing() {
		return herdr.Core{}, errors.Newf("the agents' herdr-core does not listen at %s", herdr.AgentsSocket())
	}
	return herdr.AgentsCore(), nil
}

// 「[Opus 5.5] coreOf is the core the session is in: the first that holds it live, of the」
// 「[Opus 5.5] one new sessions start in and those held before it; the one new sessions start」
// 「[Opus 5.5] in where none does. A core held before that is not heard is an error: the」
// 「[Opus 5.5] session may be in it, and a second one is not started beside it.」
// "old ones unaffectd"
func (s Said) coreOf(ctx context.Context) (herdr.Core, error) {
	chosen, err := s.sessionCore()
	if err != nil {
		return herdr.Core{}, err
	}
	for _, core := range append([]herdr.Core{chosen}, s.Held...) {
		_, _, live, err := terminalOf(ctx, core, s.Session)
		if err != nil {
			return herdr.Core{}, errors.Wrapf(err, "whether the session %s is in herdr-core %+v did not read", s.Session, core)
		}
		if live {
			return core, nil
		}
	}
	return chosen, nil
}

// 「[Fable 5.2] GoesOnIn is the session a turn said in s.Session is in by now: the same, or」
// 「[Fable 5.2] the one its Claude Code went on in, between turns or in a terminal a person」
// 「[Fable 5.2] had open. Asked before a turn, so the turn is written down where it is said.」
func (s Said) GoesOnIn(ctx context.Context) (string, error) {
	if !s.Apart || (s.Herdr == "" && !s.Agents) {
		return s.Session, nil
	}
	core, err := s.coreOf(ctx)
	if err != nil {
		return "", err
	}
	name, term, live, err := terminalOf(ctx, core, s.Session)
	if err != nil || !live {
		return s.Session, err
	}
	now, err := sessionNow(filepath.Join(s.Home, "claude"), term.Pid)
	if err != nil {
		return "", err
	}
	if now == "" || now == s.Session {
		return s.Session, nil
	}
	return now, labelSession(ctx, core, name, now)
}
