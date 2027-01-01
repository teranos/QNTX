package claudecode

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/teranos/QNTX/internal/effort"
	"github.com/teranos/QNTX/internal/herdr"
	"github.com/teranos/QNTX/internal/mycelia"
	errors "github.com/teranos/sacred-error"
)

// A session in herdr-core is one Claude Code that stays open in a terminal of
// herdr-core's: what is said is pasted into it, herdr-core says when its turn
// ended, as Claude Code reports it, and what it said is read from the session
// Claude Code writes down.
//
// 「So, it makes sense to use more of hc right? Wouldn't it replace a lot of our current harness specific code」

// sessionType is the first line of a turn's stream when the turn is said in a
// session in herdr-core: what it was said in, and from where it is read on.
const (
	sessionType    = "qntx"
	sessionSubtype = "hc_session"
)

// sessionStarts is how long a session started in herdr-core is given to say it
// is ready, as Claude Code reports it to herdr-core.
var sessionStarts = 90 * time.Second

// sessionSilent is how long a session that is said to is given to start
// working or write something down.
var sessionSilent = 3 * time.Minute

// sessionWaitsOnAPerson is how long a session that waits on a person is
// waited on before the turn answers that it waits.
var sessionWaitsOnAPerson = time.Hour

// 「[Opus 5.5] roomFrom is the mycelia room in the agents' core is decided from: this」
// 「[Opus 5.5] machine's, as the user the turn runs as asks it.」
var roomFrom = func() (herdr.Mycelia, error) {
	socket, err := mycelia.SocketOfNode()
	if err != nil {
		return nil, err
	}
	return herdr.MyceliaAt(socket), nil
}

// 「[Opus 5.5] roomSaid is told what was decided of room in the agents' core: the plugin's」
// 「[Opus 5.5] stderr, which the node keeps as the plugin's log.」
var roomSaid = func(line string) { _, _ = fmt.Fprintln(os.Stderr, line) }

// inSession is where a turn said in a session in herdr-core is read from.
type inSession struct {
	// 「[Fable 5.2] HC is herdr-core's own client, through which the node's core is asked.」
	// 「[Fable 5.2] Socket is set in its place for the agents' core, and in a turn said」
	// 「[Fable 5.2] before the node asked through hc. Terminal is the session's, by name.」
	HC       string `json:"hc,omitempty"`
	Socket   string `json:"socket,omitempty"`
	Terminal string `json:"terminal"`
	Session  string `json:"session"`
	// Log is the session as Claude Code writes it down, and From where the
	// turn begins in it.
	Log  string `json:"log"`
	From int64  `json:"from"`
	// Sent is when it was said, in milliseconds: herdr-core's word on the
	// session from then on is the turn's.
	Sent int64 `json:"sent"`
	// Cost is what the session had cost before the turn.
	Cost float64 `json:"cost"`
	Pid  int     `json:"pid"`
}

// terminalName is the session's terminal in herdr-core: 1 to 32 of a-z 0-9 - _.
func terminalName(session string) string {
	name := "qntx-" + strings.ReplaceAll(strings.ToLower(session), "-", "")
	if len(name) > 32 {
		name = name[:32]
	}
	return name
}

var notAlphanumeric = regexp.MustCompile(`[^a-zA-Z0-9]`)

// sessionLog is where Claude Code under config writes session down when it runs at.
func sessionLog(config, at, session string) string {
	return filepath.Join(config, "projects", notAlphanumeric.ReplaceAllString(at, "-"), session+".jsonl")
}

// 「[Fable 5.2] core is the herdr-core the turn was said in.」
func (t inSession) core() herdr.Core {
	return herdr.Core{HC: t.HC, Socket: t.Socket}
}

// 「[Opus 5.5] DoorsLabel is the label a session's terminal keeps of the doors it was given:」
// 「[Opus 5.5] each MCP server's URL, as the session was started with them.」
const DoorsLabel = "qntx-doors"

// 「[Opus 5.6] GovernedLabel is the label it keeps of what governed its agent as it was started (Said.Governed).」
const GovernedLabel = "qntx-governed"

// 「[Opus 5.5] doors is each MCP server's URL the turn is said with, in one line.」
// 「[Opus 5.6] And where its sign-in is kept, when that is not its config dir: a session」
// 「[Opus 5.6] started on a sign-in kept elsewhere is ended between turns and resumed.」
func (s Said) doors() string {
	urls := make([]string, 0, len(s.MCP))
	for _, server := range s.MCP {
		urls = append(urls, server.URL)
	}
	for _, kv := range s.Env {
		if strings.HasPrefix(kv, loginDirKey) {
			urls = append(urls, kv)
		}
	}
	return strings.Join(urls, " ")
}

// 「[Opus 5.6] SignInLabel is the label a session's terminal keeps of the token it was started on:」
// 「[Opus 5.6] the start of its hash, so a session goes on on the token its namespace holds now.」
const SignInLabel = "qntx-sign-in"

// "Phases 6 is really like the North Star here"
//
// 「[Opus 5.5] HomeLabel is the label a session's terminal keeps of its agent's home」
// 「[Opus 5.5] (Said.Home): which agent it is, as the node keeps them, so a node can say」
// 「[Opus 5.5] whose each of its terminals is.」
const HomeLabel = "qntx-home"

func (s Said) signIn() string {
	if s.Token == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(s.Token))
	return hex.EncodeToString(sum[:6])
}

// 「[Opus 5.5] endedToResume is whether a live session is ended between turns and resumed:」
// 「[Opus 5.5] one started before the node started that was given other doors than it is」
// 「[Opus 5.5] now, or one herdr-core never had a status from.」
//
// 「[Fable 5.2] Or one that did not reach the node since it started. Claude Code tries a」
// 「[Fable 5.2] server that went away five times and then never again: on q it gave up at」
// 「[Fable 5.2] 2026-12-16 23:57:21, the node's door was open again at 23:57:34, and the Node」
// 「[Fable 5.2] Agent answered without the node's sigils from then on.」
//
// "I can write what governs the agents myself, in my Obsidian, as pbt, and it reaches them without any agent in between."
//
// 「[Opus 5.6] Or one started under anything but what governs its agent now.」
func endedToResume(term hcTerminal, doors, governed string, nodeStarted time.Time, reached bool) bool {
	if term.Status == nil {
		return true
	}
	if governed != "" && term.Labels[GovernedLabel] != governed {
		return true
	}
	return term.CreatedMS < nodeStarted.UnixMilli() && (!reached || term.Labels[DoorsLabel] != doors)
}

// hcTerminal is what herdr-core says of a terminal.
type hcTerminal = herdr.Terminal

// hcGet is the terminal as herdr-core says it, and whether it is live.
//
// "In terms of making a big push on the herdr-core phases work."
//
// 「[Opus 5.5] As the core's feed last heard it, where the feed holds it (herdr phase 4):」
// 「[Opus 5.5] a turn read on every 200 ms asked the core each time. One the feed does」
// 「[Opus 5.5] not hold yet, as one just started, is asked of the core.」
func hcGet(ctx context.Context, core herdr.Core, terminal string) (hcTerminal, bool, error) {
	if heard, held, err := herdr.FeedOf(core).Terminal(terminal); err == nil && held {
		return heard, heard.State == "live", nil
	}
	var got hcTerminal
	if err := core.Call(ctx, "terminal.get", map[string]any{"terminal": terminal}, &got); err != nil {
		var refused *herdr.Refused
		if errors.As(err, &refused) {
			return hcTerminal{}, false, nil
		}
		return hcTerminal{}, false, err
	}
	return got, got.State == "live", nil
}

// sayInSession says it in the session's terminal, starting the session there
// when none is open, and writes the turn's first line to the stream. sent is
// whether it was said: one that was not runs as before, and err says why.
func (s Said) sayInSession(ctx context.Context, config, at string, env []string, stream string) (sent bool, err error) {
	core, err := s.sessionCore()
	if err != nil {
		return false, err
	}
	name, term, live, err := terminalOf(ctx, core, s.Session)
	if err != nil {
		return false, err
	}
	// A session started before this node reaches the node it was started by:
	// its MCP servers stopped answering when that node did, and Claude Code
	// does not reach them again. It is ended between turns and resumed.
	//
	// "In terms of making a big push on the herdr-core phases work."
	//
	// 「[Opus 5.5] Unless its doors are where they were (herdr phase 5): Claude Code asks an」
	// 「[Opus 5.5] MCP server that went away again, and finds it where it was. On q the Node」
	// 「[Opus 5.5] Agent's lost the node's MCP at the restarts of 2026-12-13 22:48 and 2026-12-14」
	// 「[Opus 5.5] 09:02, and had it again in the same turn, at the door it keeps. A session is」
	// 「[Opus 5.5] ended for the node it was started by only when a door it was given moved.」
	// 「[Fable 5.2] Or when it gave up on the node while it was away (endedToResume).」
	//
	// 「[Opus 5.5] A session herdr-core never had a status from is no session a turn can be
	// 「[Fable 5.2, Opus 5.5] said in: what is pasted sits unsent and nothing says when it is done (chat:node,」
	// 2026-12-11 15:44 to 16:37). It is ended and resumed as well.」
	doors := s.doors()
	if live && (endedToResume(term, doors, s.Governed, nodeStarted, s.Reached) || term.Labels[SignInLabel] != s.signIn()) {
		if err := core.Call(ctx, "terminal.kill", map[string]any{"terminal": name}, nil); err != nil {
			return false, errors.Wrapf(err, "the session %s, started before this node or never heard from, was not ended to be resumed", name)
		}
		if err := gone(ctx, core, name); err != nil {
			return false, err
		}
		live, s.Resumes = false, true
		name = terminalName(s.Session)
	}
	// 「[Opus 5.6] Read on from before the session starts: what its controls say as it does is of this turn.」
	log := sessionLog(config, at, s.Session)
	from := int64(0)
	if info, err := os.Stat(log); err == nil {
		from = info.Size()
	}
	if !live {
		if err := onboarded(config, at); err != nil {
			return false, err
		}
		args := []string{"--model", s.Model, "--effort", effort.Floor(s.Effort), "--permission-mode", s.Mode}
		if len(s.Allow) > 0 {
			args = append(args, "--allowedTools", strings.Join(s.Allow, ","))
		}
		if s.Resumes {
			args = append(args, "--resume", s.Session)
		} else {
			args = append(args, "--session-id", s.Session)
		}
		args = append(args, s.told()...)
		if len(s.MCP) > 0 {
			args = append(args, "--mcp-config", s.mcpConfig(), "--strict-mcp-config")
		}
		var command []string
		cwd := at
		if s.Agents {
			if err := herdr.PlaceClaude(s.Binary); err != nil {
				return false, err
			}
			if err := herdr.GiveToAgents(s.Home); err != nil {
				return false, err
			}
			// "2 isn’t based on anything when we upgrade the node"
			m, err := roomFrom()
			if err != nil {
				return false, err
			}
			said := roomSaid
			if s.Waits != nil {
				said = func(line string) { roomSaid(line); s.Waits(line) }
			}
			if err := herdr.Room(ctx, core, m, name, said); err != nil {
				return false, err
			}
			command, cwd = herdr.AsAgents(at, args), herdr.CoreHome
		} else {
			binary, argv, err := Invocation(s.Binary, args)
			if err != nil {
				return false, err
			}
			command = append([]string{binary}, argv...)
		}
		environment := map[string]string{}
		for _, kv := range env {
			if key, value, ok := strings.Cut(kv, "="); ok && key != "" {
				environment[key] = value
			}
		}
		run := map[string]any{"argv": command, "cwd": cwd, "env": environment, "name": name,
			"labels": map[string]string{SessionLabel: s.Session, herdr.SentLabel: "0", DoorsLabel: doors, GovernedLabel: s.Governed, SignInLabel: s.signIn(), HomeLabel: s.Home}, "no_parent": true, "no_notify": true}
		if err := core.Call(ctx, "terminal.run", run, nil); err != nil {
			return false, err
		}
		if term, err = ready(ctx, core, name); err != nil {
			// 「[Opus 5.5] One that never said it was ready is not left for the next turn.」
			if kill := core.Call(context.WithoutCancel(ctx), "terminal.kill", map[string]any{"terminal": name}, nil); kill != nil {
				err = errors.WithSecondaryError(err, kill)
			}
			return false, err
		}
	}
	if term.Status != nil && term.Status.State == "blocked" {
		return false, errors.Newf("the session %s in herdr-core waits on a person (%s): %s", name, term.Status.Kind, term.Status.Msg)
	}

	cost, err := costIn(log)
	if err != nil {
		return false, err
	}
	turn := inSession{HC: core.HC, Socket: core.Socket, Terminal: name, Session: s.Session, Log: log, From: from, Sent: time.Now().UnixMilli(), Cost: cost, Pid: term.Pid}
	first, err := json.Marshal(Message{Type: sessionType, Subtype: sessionSubtype, Result: string(mustJSON(turn))})
	if err != nil {
		return false, errors.Wrap(err, "the turn's first line did not marshal")
	}
	if err := os.WriteFile(stream, append(first, '\n'), 0o600); err != nil {
		return false, errors.Wrapf(err, "the turn's first line was not written to %s", stream)
	}
	if err := os.WriteFile(stream+".pid", []byte(strconv.Itoa(term.Pid)), 0o600); err != nil {
		return false, errors.Wrapf(err, "the session's pid was not kept beside %s", stream)
	}
	// 「[Opus 5.5] The agent is labelled with when its turn is said, before it is: until its」
	// 「[Opus 5.5] status changes after that, it is not closed as idle (herdr.SentLabel).」
	// 「[Opus 5.5] A session started before HomeLabel was is given it with its next turn.」
	label := map[string]any{"terminal": name, "labels": map[string]string{herdr.SentLabel: strconv.FormatInt(turn.Sent, 10), HomeLabel: s.Home}}
	if err := core.Call(ctx, "terminal.label", label, nil); err != nil {
		return false, errors.WithSecondaryError(err, ended(stream))
	}
	if err := core.Call(ctx, "terminal.send", map[string]any{"terminal": name, "text": s.Says}, nil); err != nil {
		return false, errors.WithSecondaryError(err, ended(stream))
	}
	return true, nil
}

// nodeStarted is when this node's process started.
var nodeStarted = time.Now()

// gone waits for the session's terminal to end.
func gone(ctx context.Context, core herdr.Core, name string) error {
	deadline := time.Now().Add(sessionStarts)
	for {
		_, live, err := hcGet(ctx, core, name)
		if err != nil {
			return err
		}
		if !live {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.Newf("the session %s in herdr-core did not end within %s", name, sessionStarts)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// ready waits for the session to say, to herdr-core, that it can be said to.
func ready(ctx context.Context, core herdr.Core, name string) (hcTerminal, error) {
	deadline := time.Now().Add(sessionStarts)
	for {
		term, live, err := hcGet(ctx, core, name)
		if err != nil {
			return hcTerminal{}, err
		}
		if !live {
			return hcTerminal{}, errors.Newf("the session %s ended in herdr-core as it started", name)
		}
		if term.Status != nil && term.Status.State != "working" {
			return term, nil
		}
		if time.Now().After(deadline) {
			return hcTerminal{}, errors.Newf("the session %s in herdr-core did not say it was ready within %s", name, sessionStarts)
		}
		select {
		case <-ctx.Done():
			return hcTerminal{}, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// "the session qntx-d9aa534217f147a9b175646c478 in herdr-core waits on a person (): dialog open"
// 「[Fable 5.2] rendererOffers is how often Claude Code offers its fullscreen renderer」
// 「[Fable 5.2] before it stops: at that count in .claude.json it offers it no more」
// 「[Fable 5.2] (2.1.322: fullscreenUpsellSeenCount below 3 opens the dialog).」
const rendererOffers = 3

// 「[Fable 5.2] onboarded marks config's Claude Code as set up, at as trusted and the」
// 「[Fable 5.2] fullscreen renderer as offered, so a session started there asks nobody」
// 「[Fable 5.2] anything before it is said to.」
func onboarded(config, at string) error {
	path := filepath.Join(config, ".claude.json")
	held := map[string]any{}
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return errors.Wrapf(err, "%s did not read", path)
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &held); err != nil {
			return errors.Wrapf(err, "%s is not JSON", path)
		}
	}
	projects, _ := held["projects"].(map[string]any)
	if projects == nil {
		projects = map[string]any{}
	}
	project, _ := projects[at].(map[string]any)
	if project == nil {
		project = map[string]any{}
	}
	offered, _ := held["fullscreenUpsellSeenCount"].(float64)
	if held["hasCompletedOnboarding"] == true && held["theme"] != nil && project["hasTrustDialogAccepted"] == true && offered >= rendererOffers {
		return nil
	}
	if offered < rendererOffers {
		held["fullscreenUpsellSeenCount"] = rendererOffers
	}
	held["hasCompletedOnboarding"] = true
	if held["theme"] == nil {
		held["theme"] = "dark"
	}
	project["hasTrustDialogAccepted"] = true
	projects[at] = project
	held["projects"] = projects
	body, err := json.MarshalIndent(held, "", "  ")
	if err != nil {
		return errors.Wrapf(err, "%s did not marshal", path)
	}
	return errors.Wrapf(os.WriteFile(path, body, 0o600), "%s was not written", path)
}

// costIn is what the session written down at log had cost, as its last
// cost-state says: none written down is nothing yet.
func costIn(log string) (float64, error) {
	file, err := os.Open(log)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, errors.Wrapf(err, "%s did not open", log)
	}
	defer file.Close()
	cost := 0.0
	lines := bufio.NewReaderSize(file, 1<<20)
	for {
		line, err := lines.ReadBytes('\n')
		if len(line) > 0 && strings.Contains(string(line), `"cost-state"`) {
			var m Message
			if json.Unmarshal(line, &m) == nil && m.Type == "cost-state" {
				cost = m.TotalCostUSD
			}
		}
		if errors.Is(err, io.EOF) {
			return cost, nil
		}
		if err != nil {
			return 0, errors.Wrapf(err, "%s did not read", log)
		}
	}
}

func mustJSON(v any) []byte {
	body, _ := json.Marshal(v)
	return body
}

// followSession reads a turn said in a session in herdr-core on, from where it
// was last read in the session's log, handing each message to each and copying
// it into the stream, until herdr-core says the turn ended. Its answer is the
// last thing the agent said, and what the turn cost.
func followSession(ctx context.Context, stream string, turn inSession, each func(Message)) (Answer, error) {
	// 「[Fable 5.2] session and log are the session it is in, which a /clear changes while the」
	// 「[Fable 5.2] turn is followed. How far it was read is kept with which one it was read in.」
	session, log, from := turn.Session, turn.Log, turn.From
	logOf := func(session string) string { return filepath.Join(filepath.Dir(turn.Log), session+".jsonl") }
	if held, err := os.ReadFile(stream + ".hc"); err == nil {
		kept := strings.Fields(string(held))
		if len(kept) > 0 {
			if read, err := strconv.ParseInt(kept[0], 10, 64); err == nil {
				from = read
			}
		}
		if len(kept) > 1 && kept[1] != session {
			session, log = kept[1], logOf(kept[1])
		}
	}
	out, err := os.OpenFile(stream, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return Answer{}, errors.Wrapf(err, "the stream %s did not open to copy the session into", stream)
	}
	defer out.Close()

	answer := Answer{Session: turn.Session}
	// 「[Fable 5.2] A node that stopped had read on in another: that one is gone on in.」
	if session != turn.Session {
		if err := labelSession(ctx, turn.core(), turn.Terminal, session); err != nil {
			answer.NotLetGo = err
		} else {
			answer.WentOn = session
		}
	}
	cost := turn.Cost
	// 「[Fable 5.2, Opus 5.5] A command Claude Code runs itself (/effort, /model) is no turn: it」
	// 「[Fable 5.2, Opus 5.5] writes down what it printed and the session never works, so herdr-core」
	// 「[Fable 5.2, Opus 5.5] says nothing new of it. What it printed is the turn's answer.」
	ranItself := ""
	drain := func() error {
		file, err := os.Open(log)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return errors.Wrapf(err, "the session %s did not open", log)
		}
		defer file.Close()
		if _, err := file.Seek(from, io.SeekStart); err != nil {
			return errors.Wrapf(err, "the session %s did not seek to %d", log, from)
		}
		lines := bufio.NewReaderSize(file, 1<<20)
		for {
			line, err := lines.ReadBytes('\n')
			if err != nil {
				// A line not yet ended is read once it is.
				if errors.Is(err, io.EOF) {
					return nil
				}
				return errors.Wrapf(err, "the session %s did not read", log)
			}
			from += int64(len(line))
			var m Message
			if json.Unmarshal(line, &m) == nil && (session == turn.Session || !saidBefore(m, turn.Sent)) {
				switch m.Type {
				case "cost-state":
					cost = m.TotalCostUSD
				case "attachment":
					if len(HooksSaid(m)) == 0 {
						break
					}
					each(m)
					if _, err := out.Write(line); err != nil {
						return errors.Wrapf(err, "the session was not copied into %s", stream)
					}
				case "user", "assistant":
					if m.Type == "assistant" {
						if text := saidText(m); text != "" {
							answer.Text = text
						}
					}
					if printed, ok := printedItself(m); ok {
						ranItself = printed
					}
					each(m)
					if _, err := out.Write(line); err != nil {
						return errors.Wrapf(err, "the session was not copied into %s", stream)
					}
				}
			}
			if err := os.WriteFile(stream+".hc", []byte(strconv.FormatInt(from, 10)+" "+session), 0o600); err != nil {
				return errors.Wrapf(err, "how far %s was read was not kept", log)
			}
		}
	}

	// 「[Fable 5.2] goOn reads what is left in the session, and turns to the one its Claude Code」
	// 「[Fable 5.2] went on in, from the start of it. One whose terminal is not labelled with it」
	// 「[Fable 5.2] is not kept by the node: the next turn asks again (GoesOnIn).」
	goOn := func() error {
		now, err := sessionNow(filepath.Dir(filepath.Dir(filepath.Dir(turn.Log))), turn.Pid)
		if err != nil || now == "" || now == session {
			return err
		}
		if err := drain(); err != nil {
			return err
		}
		session, log, from = now, logOf(now), 0
		if err := labelSession(ctx, turn.core(), turn.Terminal, now); err != nil {
			answer.NotLetGo = errors.WithSecondaryError(err, answer.NotLetGo)
			return nil
		}
		answer.WentOn = now
		return nil
	}

	// A session that neither works nor writes anything down is not answering:
	// the turn ends unanswered rather than being waited on for ever.
	progressed, at := time.Now(), from
	for {
		if err := goOn(); err != nil {
			return Answer{}, err
		}
		if err := drain(); err != nil {
			return Answer{}, err
		}
		if session != turn.Session && answer.Text == "" && ranItself == "" && time.Since(progressed) > goesOnQuiet {
			ranItself = wentOnSays
		}
		if from != at {
			progressed, at = time.Now(), from
		}
		term, live, err := hcGet(ctx, turn.core(), turn.Terminal)
		if err == nil && term.Status != nil && term.Status.State == "working" {
			progressed = time.Now()
		}
		// A session that waits on a person is not silent: the person is shown
		// it (hcB), and it goes on once they answer. Unanswered for as long as
		// a person is waited on, the turn answers that it waits.
		blocked := err == nil && term.Blocked() && term.StatusMS > turn.Sent
		if blocked && time.Since(time.UnixMilli(term.StatusMS)) < sessionWaitsOnAPerson {
			progressed = time.Now()
		}
		if err == nil && ranItself != "" && answer.Text == "" && term.Status != nil && term.Status.State != "working" && !term.Blocked() {
			result := Message{Type: "result", Subtype: "success", SessionID: turn.Session, Result: ranItself, CostUSD: cost - turn.Cost}
			if line, err := json.Marshal(result); err == nil {
				_, _ = out.Write(append(line, '\n'))
			}
			each(result)
			answerFrom(&answer, result)
			return answer, ended(stream)
		}
		if time.Since(progressed) > sessionSilent {
			return Answer{}, errors.WithSecondaryError(errors.Newf("the session %s in herdr-core neither worked nor wrote anything down for %s", turn.Terminal, sessionSilent), ended(stream))
		}
		if err != nil && ctx.Err() == nil {
			return Answer{}, err
		}
		if err == nil && !live {
			return Answer{}, errors.WithSecondaryError(errors.Newf("the session %s ended in herdr-core before its turn did", turn.Terminal), ended(stream))
		}
		if err == nil && term.Status != nil && term.StatusMS > turn.Sent && term.Status.State != "working" && (!blocked || time.Since(time.UnixMilli(term.StatusMS)) >= sessionWaitsOnAPerson) &&
			(session == turn.Session || answer.Text != "" || blocked || term.Status.State == "error") {
			// 「[Fable 5.2] Gone on in another as it ended, it is read there before it is over.」
			was := session
			if err := goOn(); err != nil {
				return Answer{}, err
			}
			if session != was {
				progressed = time.Now()
				continue
			}
			if err := drain(); err != nil {
				return Answer{}, err
			}
			result := Message{Type: "result", Subtype: "success", SessionID: turn.Session, Result: answer.Text, CostUSD: cost - turn.Cost}
			switch term.Status.State {
			case "blocked":
				result.Subtype, result.IsError = "blocked", true
				result.Result = "the session waits on a person (" + term.Status.Kind + "): " + term.Status.Msg
			case "error":
				result.Subtype, result.IsError = "error", true
				result.Result = "the session reported an error: " + term.Status.Msg
			}
			if line, err := json.Marshal(result); err == nil {
				_, _ = out.Write(append(line, '\n'))
			}
			each(result)
			answerFrom(&answer, result)
			return answer, ended(stream)
		}
		select {
		case <-ctx.Done():
			return Answer{}, errors.Wrapf(ctx.Err(), "the turn in %s was left to be read on", turn.Terminal)
		case <-time.After(followEvery):
		}
	}
}

// 「[Fable 5.2, Opus 5.5] printedItself is what a command Claude Code ran itself printed, as the user」
// 「[Fable 5.2, Opus 5.5] message it writes it down in says.」
func printedItself(m Message) (string, bool) {
	if m.Type != "user" || m.Message == nil {
		return "", false
	}
	var said string
	if json.Unmarshal(m.Message.Content, &said) != nil {
		return "", false
	}
	const opens, closes = "<local-command-stdout>", "</local-command-stdout>"
	printed, found := strings.CutPrefix(strings.TrimSpace(said), opens)
	if !found {
		return "", false
	}
	printed = strings.TrimSpace(strings.TrimSuffix(printed, closes))
	if printed == "" {
		printed = "done"
	}
	return printed, true
}

// saidText is the text an assistant message says, its text blocks joined.
func saidText(m Message) string {
	parts := []string{}
	for _, block := range m.Blocks() {
		if block.Type == "text" && block.Text != "" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// 「[Fable 5.2] wentOnSays answers a turn that did no more than go on in another session.」
const wentOnSays = "It goes on in another session from here."

// 「[Fable 5.2] saidBefore is whether m was written down before ms: a session gone on in can」
// 「[Fable 5.2] hold what was said in it before this turn.」
func saidBefore(m Message, ms int64) bool {
	at, err := time.Parse(time.RFC3339, m.Timestamp)
	return err == nil && at.UnixMilli() < ms
}
