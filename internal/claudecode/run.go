package claudecode

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/teranos/QNTX/internal/agentenv"
	"github.com/teranos/QNTX/internal/effort"
	"github.com/teranos/QNTX/internal/sacred"
	errors "github.com/teranos/sacred-error"
)

// Said is one thing said to a session of Claude Code, and how it is run for it.
// The loop is Claude Code's (ADR-048): this starts the process and reads what
// it prints.
type Said struct {
	// Binary is the pinned Claude Code, as Ensure left it.
	Binary string
	// Home is the agent's own directory: its config under claude, its work
	// under work. Nothing of whoever runs the node is read from or written to.
	Home string
	// Session is the session's UUID, and Resumes whether it exists already.
	Session string
	Resumes bool
	Says    string
	Model   string
	Effort  string
	// Token is the Claude plan token, handed over in the environment.
	Token string
	// System is what this agent additionally is, appended to what Claude Code is.
	System string
	// 「[Opus 5.6] Governed names what governs the agent as it is said this: System, and its controls. A session」
	// 「[Opus 5.6] kept open that was started under anything else is ended between turns and resumed.」
	Governed string
	MCP      []MCPServer
	// Mode is the permission mode the session runs in, as Claude Code names
	// them. Whoever says it names it: nothing here picks one.
	Mode string
	// Allow is the tools the session may use without being asked, each by
	// Claude Code's own name for it.
	Allow []string
	// In is the repository of its work the turn is said in, as owner/repo: it
	// runs in that checkout, so what stands there, a project's rituals, is
	// where its hooks stand. Empty, it runs in its work.
	In string
	// Env is what the session's environment holds beyond what this sets, each
	// NAME=value. What the session runs inherits it.
	Env []string
	// 「[Opus 5.5] Apart is whether the turn runs apart from the node: in the session」
	// 「[Opus 5.5] herdr-core keeps open, so the node stopping is not the turn stopping.」
	Apart bool
	// 「[Fable 5.2] Herdr is herdr-core's own client (hc), through which a turn apart is said.」
	Herdr string
	// 「[Opus 5.5] Agents is whether the turn is said in the agents' core, run as」
	// 「[Opus 5.5] qntx-agents (herdr phase 2), rather than in root's.」
	Agents bool
	// 「[Fable 5.2] Reached is whether the agent's Claude Code reached the node since it started.」
	Reached bool
	// 「[Opus 5.5] Own is where in Home what is this agent's alone is kept, its MCP config: an
	// 「[Opus 5.5] element's agent shares the Node Agent's home, and one mcp.json there had chat:node's turn」
	// 「[Opus 5.5] point the Node Agent's MCP at chat:node's door (2026-12-11 21:10). Empty is Home itself.」」
	Own string
	// Started is told the stream the turn prints to, once its process runs:
	// the moment the turn is being done, and where it can be read on from.
	Started func(stream string)
	// "Doesn’t seem like anything is happening"
	//
	// 「[Opus 5.5] Waits is told, before the turn's agent starts in the agents' core, each」
	// 「[Opus 5.5] decision made of room for it and what it was made from: that it waits, what」
	// 「[Opus 5.5] was closed for it, that it starts. Nil tells nobody.」
	Waits func(said string)
}

// MCPServer is one MCP server the session reaches over HTTP, and the bearer it
// presents there.
type MCPServer struct {
	Name   string
	URL    string
	Bearer string
}

// Message is one line of the stream Claude Code prints: the session starting,
// what the model said or reached for, what a tool answered, and the result.
type Message struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype"`
	SessionID string `json:"session_id"`
	Timestamp string `json:"timestamp"`
	// On the system message that starts a run.
	Model   string `json:"model"`
	Version string `json:"claude_code_version"`
	// On an assistant or user message.
	Message *struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	// On a stream_event: the API's own event, whole.
	Event json.RawMessage `json:"event"`
	// On the result.
	Result  string  `json:"result"`
	IsError bool    `json:"is_error"`
	CostUSD float64 `json:"total_cost_usd"`
	TookMS  int64   `json:"duration_ms"`
	Denials []struct {
		Tool string `json:"tool_name"`
	} `json:"permission_denials"`
	// On a session's cost-state, as Claude Code writes the session down.
	TotalCostUSD float64 `json:"totalCostUSD"`
	// 「[Opus 5.6] On a hook's own line: in a session, an attachment; under -p, a hook_response.」
	Attachment json.RawMessage `json:"attachment,omitempty"`
	HookEvent  string          `json:"hook_event,omitempty"`
	Output     string          `json:"output,omitempty"`
}

// Block is one part of what a message carries: text, a tool reached for, or
// what a tool answered.
type Block struct {
	Type  string          `json:"type"`
	Text  string          `json:"text"`
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
	// On a thinking block.
	Thinking string `json:"thinking"`
	// On a tool_result: the call it answers, and what the tool said, a string
	// or blocks of text.
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

// Said is a tool_result's content as text: the string it is, or its text
// blocks joined.
func (b Block) Said() string {
	var text string
	if json.Unmarshal(b.Content, &text) == nil {
		return text
	}
	var blocks []Block
	if json.Unmarshal(b.Content, &blocks) != nil {
		return string(b.Content)
	}
	parts := make([]string, 0, len(blocks))
	for _, block := range blocks {
		if block.Type == "text" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// Blocks is the parts of a message. One whose content is plain text has none.
func (m Message) Blocks() []Block {
	if m.Message == nil {
		return nil
	}
	var blocks []Block
	if err := json.Unmarshal(m.Message.Content, &blocks); err != nil {
		return nil
	}
	return blocks
}

// Answer is how a run ended, as Claude Code's own result says it.
type Answer struct {
	// NotLetGo is what the node did not tidy after a turn that ran: what it
	// was handed, its pid. Kept with the answer, never in place of it, and
	// said by whoever reads it.
	NotLetGo error
	Text     string
	// IsError is Claude Code reporting that the turn failed, in Text's words,
	// and Subtype which way.
	IsError bool
	Subtype string
	Session string
	// 「[Fable 5.2] WentOn is the session it went on in, where that is another than it was said」
	// 「[Fable 5.2] in: what is said next is said there.」
	WentOn  string
	Model   string
	Version string
	CostUSD float64
	Took    time.Duration
	// Denied is each tool the session reached for and was not allowed, once.
	Denied []string
}

// stderrKept is how much of what Claude Code wrote to stderr an error carries.
const stderrKept = 4096

// Run says it and reads the stream to its result, handing each message to
// each as it arrives. A run that prints no result is an error carrying what
// Claude Code wrote to stderr.
func (s Said) Run(ctx context.Context, each func(Message)) (Answer, error) {
	if s.Mode == "" {
		return Answer{}, errors.New("no permission mode was named for the session, and none is assumed")
	}
	if s.Started == nil {
		return Answer{}, errors.New("nothing is told where the turn prints once it runs, and nobody is assumed")
	}
	config, work := filepath.Join(s.Home, "claude"), filepath.Join(s.Home, "work")
	for _, dir := range []string{config, work} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return Answer{}, errors.Wrapf(err, "could not create %s", dir)
		}
	}
	at, err := s.place(work)
	if err != nil {
		return Answer{}, err
	}

	// Partial messages are the stream_event lines: the words as the model says
	// them, for whoever tails the stream while the turn runs (Tail).
	// What is said goes on stdin, not as an argument: Linux refuses one argument
	// over 131,072 bytes (MAX_ARG_STRLEN), and a turn that holds a room's
	// digest, or a delivery of what was collected, is larger than that.
	args := []string{"-p", "--output-format", "stream-json", "--verbose", "--include-partial-messages", "--include-hook-events",
		"--model", s.Model, "--effort", effort.Floor(s.Effort), "--permission-mode", s.Mode}
	if len(s.Allow) > 0 {
		args = append(args, "--allowedTools", strings.Join(s.Allow, ","))
	}
	if s.Resumes {
		args = append(args, "--resume", s.Session)
	} else {
		args = append(args, "--session-id", s.Session)
	}
	args = append(args, s.told()...)
	env := append(agentenv.Carried(), "CLAUDE_CONFIG_DIR="+config, "DISABLE_AUTOUPDATER=1")
	env = append(env, s.Env...)
	if s.Token != "" {
		env = append(env, "CLAUDE_CODE_OAUTH_TOKEN="+s.Token)
	}
	if len(s.MCP) > 0 {
		path, bearers, err := s.writeMCP()
		if err != nil {
			return Answer{}, err
		}
		args = append(args, "--mcp-config", path, "--strict-mcp-config")
		env = append(env, bearers...)
	}

	turns := turnsDir(s.Home)
	if err := os.MkdirAll(turns, 0o700); err != nil {
		return Answer{}, errors.Wrapf(err, "could not create %s", turns)
	}
	stream := newStream(s.Home, s.Session)
	// 「[Opus 5.5] A turn apart is said in the session herdr-core keeps open, and nowhere」
	// 「[Opus 5.5] else: herdr-core is what keeps it when the node stops.」
	if s.Apart {
		if s.Herdr == "" {
			return Answer{}, errors.New("a turn apart is said in a session herdr-core keeps open, and this node keeps no herdr-core")
		}
		if _, err := s.sayInSession(ctx, config, at, env, stream); err != nil {
			return Answer{}, errors.Wrap(err, "the turn was not said in a session in herdr-core")
		}
		s.Started(stream)
		return follow(ctx, stream, func() bool { return pidRuns(stream) }, each)
	}
	out, err := os.OpenFile(stream, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return Answer{}, errors.Wrapf(err, "could not create the stream %s", stream)
	}
	said, err := os.OpenFile(stream+".err", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return Answer{}, errors.WithSecondaryError(errors.Wrapf(err, "could not create %s.err", stream), out.Close())
	}
	// The process holds the stream and its stderr from its start on; the node
	// reads them by name, and closes what it opened once it is handed over.
	handedOver := func() error {
		if err := out.Close(); err != nil {
			return errors.WithSecondaryError(errors.Wrapf(err, "the stream %s did not close", stream), said.Close())
		}
		return errors.Wrapf(said.Close(), "%s.err did not close", stream)
	}

	binary, argv, err := Invocation(s.Binary, args)
	if err != nil {
		return Answer{}, errors.WithSecondaryError(err, handedOver())
	}
	// What is said is written whole to a file of the turn's before it starts,
	// and the file is its stdin: copied in by a goroutine of the node's, a turn
	// apart that outlives the node would read only what was copied before it
	// stopped. Unlinked once the turn holds it.
	told, err := os.CreateTemp(turns, "said-*")
	if err != nil {
		return Answer{}, errors.WithSecondaryError(errors.Wrap(err, "the file what is said is handed over in was not made"), handedOver())
	}
	letGo := func() error {
		closed := told.Close()
		return errors.WithSecondaryError(errors.Wrapf(os.Remove(told.Name()), "%s was not removed", told.Name()), closed)
	}
	if _, err := told.WriteString(s.Says); err != nil {
		return Answer{}, errors.WithSecondaryError(errors.WithSecondaryError(errors.Wrapf(err, "what is said was not written to %s", told.Name()), letGo()), handedOver())
	}
	if _, err := told.Seek(0, io.SeekStart); err != nil {
		return Answer{}, errors.WithSecondaryError(errors.WithSecondaryError(errors.Wrapf(err, "%s was not read from its start", told.Name()), letGo()), handedOver())
	}
	cmd := exec.Command(binary, argv...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr, cmd.Stdin = at, env, out, said, told
	if err := cmd.Start(); err != nil {
		return Answer{}, errors.WithSecondaryError(errors.WithSecondaryError(errors.Wrapf(err, "could not start %s", binary), letGo()), handedOver())
	}
	// Started, the turn is followed to its end whatever else fails: a failure
	// of what was handed over is returned with what it answered, and never
	// leaves a process nobody follows or waits for.
	notLetGo := errors.WithSecondaryError(handedOver(), letGo())
	if err := os.WriteFile(stream+".pid", []byte(strconv.Itoa(cmd.Process.Pid)), 0o600); err != nil {
		notLetGo = errors.WithSecondaryError(errors.Wrapf(err, "the pid of %s was not kept", stream), notLetGo)
	}
	s.Started(stream)
	var exited atomic.Bool
	waited := make(chan error, 1)
	sacred.Go("waiting on a Claude Code turn's process", func() {
		waited <- cmd.Wait()
		exited.Store(true)
	})
	answer, err := follow(ctx, stream, func() bool { return !exited.Load() }, each)
	// A process of the node's own, not apart, stops when the node does, the
	// way a person stops it, so the session is left as written. One that
	// already printed its result has answered, and its answer is returned.
	// What was not let go of is kept with the answer, never in its place: a
	// turn that answered has answered, whatever else failed around it.
	answer.NotLetGo = notLetGo
	if ctxErr := ctx.Err(); ctxErr != nil && err != nil {
		signalled := cmd.Process.Signal(os.Interrupt)
		stopped := errors.WithSecondaryError(errors.WithSecondaryError(err, signalled), <-waited)
		// One that printed its result before the node stopped has answered.
		if answer.Subtype != "" {
			answer.NotLetGo = errors.WithSecondaryError(stopped, notLetGo)
			return answer, nil
		}
		return Answer{NotLetGo: notLetGo}, stopped
	}
	return answer, err
}

// place is where the turn runs: its work, or the checkout of the repository In names there.
// Anything but an owner/repo checked out in its work is no place to say it in.
func (s Said) place(work string) (string, error) {
	if s.In == "" {
		return work, nil
	}
	refused := errors.Newf("%q is no repository of the agent's work to say a turn in: one is owner/repo, checked out under %s", s.In, work)
	parts := strings.Split(s.In, "/")
	if len(parts) != 2 {
		return "", refused
	}
	for _, part := range parts {
		// A name that is only dots climbs out of the work.
		if part == "" || strings.Trim(part, ".") == "" || strings.ContainsAny(part, `\`) {
			return "", refused
		}
	}
	// Resolved, so a link in the work that leads out of it is no checkout of it.
	root, err := filepath.EvalSymlinks(work)
	if err != nil {
		return "", errors.WithSecondaryError(refused, err)
	}
	dir, err := filepath.EvalSymlinks(filepath.Join(work, parts[0], parts[1]))
	if err != nil {
		return "", errors.WithSecondaryError(refused, err)
	}
	if within, err := filepath.Rel(root, dir); err != nil || within != filepath.Join(parts[0], parts[1]) {
		return "", errors.WithSecondaryError(refused, err)
	}
	if info, err := os.Stat(filepath.Join(dir, ".git")); err != nil || info == nil {
		return "", errors.WithSecondaryError(refused, err)
	}
	return dir, nil
}

// Holds reports whether Claude Code under home keeps the session: it writes
// each one it ran to projects/<its working directory>/<session>.jsonl.
func Holds(home, session string) bool {
	kept, err := filepath.Glob(filepath.Join(home, "claude", "projects", "*", session+".jsonl"))
	return err == nil && len(kept) > 0
}

// writeMCP writes the servers the session reaches into its home, each bearer
// named by the variable it is read from, and gives those variables set.
func (s Said) writeMCP() (string, []string, error) {
	servers := map[string]any{}
	var bearers []string
	for _, server := range s.MCP {
		entry := map[string]any{"type": "http", "url": server.URL}
		if server.Bearer != "" {
			name := "QNTX_MCP_BEARER_" + strings.ToUpper(server.Name)
			entry["headers"] = map[string]string{"Authorization": "Bearer ${" + name + "}"}
			bearers = append(bearers, name+"="+server.Bearer)
		}
		servers[server.Name] = entry
	}
	body, err := json.MarshalIndent(map[string]any{"mcpServers": servers}, "", "  ")
	if err != nil {
		return "", nil, errors.Wrap(err, "the MCP servers did not marshal")
	}
	path := s.mcpConfig()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", nil, errors.Wrapf(err, "could not create %s", filepath.Dir(path))
	}
	if err := os.WriteFile(path, body, 0o600); err != nil {
		return "", nil, errors.Wrapf(err, "could not write %s", path)
	}
	return path, bearers, nil
}

// 「[Opus 5.5] mcpConfig is where the session's MCP servers are written: the agent's own.」
func (s Said) mcpConfig() string { return filepath.Join(s.Home, s.Own, "mcp.json") }

// "I can write what governs the agents myself, in my Obsidian, as pbt, and it reaches them without any agent in between."
//
// 「[Opus 5.6] told is what the agent is told it is, as Claude Code is started with it. By default Claude Code」
// 「[Opus 5.6] records its system prompt on a conversation's first request and says that one again on every resume:」
// 「[Opus 5.6] on q, 2026-12-23, Clean's agent was handed its repositories and answered that it had none.」
// 「[Opus 5.6] https://code.claude.com/docs/en/cli-reference#system-prompt-flags-in-resumed-conversations」
func (s Said) told() []string {
	if s.System == "" {
		return nil
	}
	return []string{"--append-system-prompt", s.System, "--system-prompt-snapshot", "off"}
}
