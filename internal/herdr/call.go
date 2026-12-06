package herdr

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"time"

	errors "github.com/teranos/sacred-error"
)

// Call asks herdr-core one thing over its socket: a JSON-RPC call on a line,
// answered on a line. A nil result takes no answer.
func Call(ctx context.Context, socket, method string, params any, result any) error {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", socket)
	if err != nil {
		return errors.Wrapf(err, "herdr-core at %s was not reached to %s", socket, method)
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	}
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		return errors.Wrapf(err, "what %s takes did not marshal", method)
	}
	if _, err := conn.Write(append(body, '\n')); err != nil {
		return errors.Wrapf(err, "%s was not said to herdr-core", method)
	}
	line, err := bufio.NewReaderSize(conn, 1<<16).ReadBytes('\n')
	if err != nil {
		return errors.Wrapf(err, "herdr-core did not answer %s", method)
	}
	var answer struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(line, &answer); err != nil {
		return errors.Wrapf(err, "herdr-core's answer to %s did not read", method)
	}
	if answer.Error != nil {
		return errors.Newf("herdr-core refused %s: %s (%d)", method, answer.Error.Message, answer.Error.Code)
	}
	if result == nil {
		return nil
	}
	return errors.Wrapf(json.Unmarshal(answer.Result, result), "herdr-core's answer to %s did not read", method)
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

// Terminals is every terminal herdr-core at socket holds.
func Terminals(ctx context.Context, socket string) ([]Terminal, error) {
	var listed struct {
		Terminals []Terminal `json:"terminals"`
	}
	if err := Call(ctx, socket, "terminal.list", map[string]any{}, &listed); err != nil {
		return nil, err
	}
	return listed.Terminals, nil
}
