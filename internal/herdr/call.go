package herdr

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	errors "github.com/teranos/sacred-error"
)

// 「[Fable 5.2] Refused is herdr-core saying no to what it was asked, in its own words.」
type Refused struct {
	Method  string
	Kind    string
	Message string
	Code    int
}

func (r *Refused) Error() string {
	return "herdr-core refused " + r.Method + ": " + r.Message + " (" + strconv.Itoa(r.Code) + ")"
}

// 「[Opus 5.5, Fable 5.2] Call asks the core one thing: a JSON-RPC call on a line, answered on a」
// 「[Opus 5.5, Fable 5.2] line. A nil result takes no answer.」
func (c Core) Call(ctx context.Context, method string, params any, result any) error {
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		return errors.Wrapf(err, "what %s takes did not marshal", method)
	}
	var line []byte
	switch {
	case c.Socket != "":
		line, err = dialed(ctx, c.Socket, method, body)
	case c.HC != "":
		line, err = c.throughHC(ctx, method, body)
	default:
		return errors.Newf("no herdr-core is held to ask %s of", method)
	}
	if err != nil {
		return err
	}
	var answer struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
			Data    struct {
				Kind string `json:"kind"`
			} `json:"data"`
		} `json:"error"`
	}
	if err := json.Unmarshal(line, &answer); err != nil {
		return errors.Wrapf(err, "herdr-core's answer to %s did not read: %s", method, line)
	}
	if answer.Error != nil {
		return errors.WithStack(&Refused{Method: method, Kind: answer.Error.Data.Kind, Message: answer.Error.Message, Code: answer.Error.Code})
	}
	if result == nil {
		return nil
	}
	return errors.Wrapf(json.Unmarshal(answer.Result, result), "herdr-core's answer to %s did not read", method)
}

// 「[Fable 5.2] throughHC asks through `hc connect`, herdr-core's API over stdin and」
// 「[Fable 5.2] stdout: one line in, one line out, and hc ends when its stdin does.」
func (c Core) throughHC(ctx context.Context, method string, body []byte) ([]byte, error) {
	hc := c.HC
	cmd := c.connect(ctx)
	cmd.Stdin = bytes.NewReader(append(body, '\n'))
	var out, said bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &said
	if err := cmd.Run(); err != nil {
		return nil, errors.Wrapf(err, "%s connect did not answer %s: %s", hc, method, strings.TrimSpace(said.String()))
	}
	line, _, _ := bytes.Cut(out.Bytes(), []byte("\n"))
	if len(line) == 0 {
		return nil, errors.Newf("%s connect answered %s with nothing: %s", hc, method, strings.TrimSpace(said.String()))
	}
	return line, nil
}

// 「[Opus 5.5] connect is `hc connect` to the core's session.」
func (c Core) connect(ctx context.Context) *exec.Cmd {
	cmd := exec.CommandContext(ctx, c.HC, "connect")
	if c.Session != "" {
		cmd.Env = append(os.Environ(), "HC_SESSION="+c.Session)
	}
	return cmd
}

// 「[Opus 5.5, Fable 5.2] dialed asks over the core's socket.」
func dialed(ctx context.Context, socket, method string, body []byte) ([]byte, error) {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, errors.Wrapf(err, "herdr-core at %s was not reached to %s", socket, method)
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	if _, err := conn.Write(append(body, '\n')); err != nil {
		return nil, errors.Wrapf(err, "%s was not said to herdr-core", method)
	}
	line, err := bufio.NewReaderSize(conn, 1<<16).ReadBytes('\n')
	if err != nil {
		return nil, errors.Wrapf(err, "herdr-core did not answer %s", method)
	}
	return line, nil
}

// Status is what a program in a terminal last reported of itself to herdr-core.
type Status struct {
	// State is idle, working, done, blocked or error.
	State string `json:"state"`
	// Kind is permission, question or auth, when blocked and the program said.
	Kind string `json:"kind"`
	Msg  string `json:"msg"`
}

// Terminal is what herdr-core says of a terminal.
type Terminal struct {
	Address  string            `json:"address"`
	Name     string            `json:"name"`
	State    string            `json:"state"`
	Pid      int               `json:"pid"`
	Labels   map[string]string `json:"labels"`
	Status   *Status           `json:"status"`
	StatusMS int64             `json:"status_ms"`
	// CreatedMS is when the terminal was started, in milliseconds.
	CreatedMS int64 `json:"created_ms"`
}

// Blocked is whether the terminal's program waits on a person.
func (t Terminal) Blocked() bool {
	return t.State == "live" && t.Status != nil && t.Status.State == "blocked"
}

// 「[Opus 5.5, Fable 5.2] Terminals is every terminal the core holds.」
func (c Core) Terminals(ctx context.Context) ([]Terminal, error) {
	var listed struct {
		Terminals []Terminal `json:"terminals"`
	}
	if err := c.Call(ctx, "terminal.list", map[string]any{}, &listed); err != nil {
		return nil, err
	}
	return listed.Terminals, nil
}
