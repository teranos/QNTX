// Package mycelia asks the mycelia on this machine what the machine has, as it
// last read it. The node records none of it itself.
//
// "QNTX should not be the one to record, but can be affected by mycelia readings"
// (Ground-Institute/mycelia machine.d)
package mycelia

import (
	"bufio"
	"context"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.5] Socket is where the mycelia of home's user answers: a verb on a line, and」
// 「[Opus 5.5] its answer, "200" then a line each (mycelia.d SOCKET).」
func Socket(home string) string {
	return filepath.Join(home, ".local", "state", "ug", "mycelia.sock")
}

// 「[Opus 5.5] SocketOfNode is the socket of the mycelia of the user the node runs as.」
func SocketOfNode() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", errors.Wrap(err, "whose mycelia to ask did not read")
	}
	return Socket(home), nil
}

// 「[Opus 5.5] Unread is a number mycelia did not say: the kernel gave none, as a Mac's」
// 「[Opus 5.5] gives no memory available, or mycelia was built before it said one.」
const Unread = -1

// 「[Opus 5.5] Machine is what mycelia's socket answers `machine` (machine.d saidInto):」
// 「[Opus 5.5] when it read the machine, and the numbers used to say what fits on it.」
type Machine struct {
	// 「[Opus 5.5] At is when mycelia read it, in seconds since the epoch.」
	At int64
	// 「[Opus 5.5] MemAvailable is the bytes the kernel can give without swapping, or Unread.」
	MemAvailable int64
	// 「[Opus 5.5] WaitingMemoryAll is the part of the time since the reading before in」
	// 「[Opus 5.5] which every task with work stood still on memory, 0 to 1, or Unread.」
	WaitingMemoryAll float64
	// 「[Opus 5.5] WaitingMemory is the part in which some task did, or Unread.」
	WaitingMemory float64
	// "let's just have the data directly from the kernel, so other systems can be made to be more reactive to it as a constrained resource."
	// 「[Opus 5.5] Steal is the part of every core's time since the reading before that the」
	// 「[Opus 5.5] hypervisor kept from the machine, 0 to 1, or Unread: a Mac's kernel keeps none,」
	// 「[Opus 5.5] and a mycelia from before Ground-Institute/mycelia#95 says none.」
	Steal float64
	// "it was the resource aware part that was really like, important here"
	// 「[Opus 5.5] Busy is the part of that time that went to work, 0 to 1, or Unread.」
	Busy float64
}

// 「[Opus 5.5] Process is one of the largest processes, as `processes` answers it」
// 「[Opus 5.5] (machine.d processesSaidInto).」
type Process struct {
	Pid      int
	Resident int64
	Swapped  int64
	// 「[Opus 5.5] Unit is the systemd unit it runs in, as the kernel says it, or "-".」
	Unit string
	// 「[Opus 5.5] Name is what started it, as mycelia holds it: cut at 128 bytes.」
	Name string
}

// 「[Opus 5.5] Held is what a process holds, resident and swapped out together.」
func (p Process) Held() int64 { return p.Resident + p.Swapped }

// 「[Opus 5.5] Processes is what `processes` answers: when they were read, and the」
// 「[Opus 5.5] largest, largest first.」
type Processes struct {
	At  int64
	All []Process
}

// 「[Opus 5.5] ask says verb to the mycelia at socket and is its answer, a line each after」
// 「[Opus 5.5] "200". mycelia reads what is asked until the asker stops writing.」
func ask(ctx context.Context, socket, verb string) ([]string, error) {
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, errors.Wrapf(err, "mycelia at %s was not reached to say %s", socket, verb)
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	if _, err := conn.Write([]byte(verb + "\n")); err != nil {
		return nil, errors.Wrapf(err, "%s was not said to mycelia at %s", verb, socket)
	}
	if unix, ok := conn.(*net.UnixConn); ok {
		if err := unix.CloseWrite(); err != nil {
			return nil, errors.Wrapf(err, "mycelia at %s was not told %s was all", socket, verb)
		}
	}
	var lines []string
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 0, 1<<16), 1<<20)
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		return nil, errors.Wrapf(err, "mycelia at %s did not answer %s whole", socket, verb)
	}
	if len(lines) == 0 {
		return nil, errors.Newf("mycelia at %s answered %s with nothing", socket, verb)
	}
	if lines[0] != "200" {
		return nil, errors.Newf("mycelia at %s did not say %s: %s", socket, verb, strings.Join(lines, " "))
	}
	return lines[1:], nil
}

// 「[Opus 5.5] ReadMachine is what the mycelia at socket last read of the machine.」
func ReadMachine(ctx context.Context, socket string) (Machine, error) {
	lines, err := ask(ctx, socket, "machine")
	if err != nil {
		return Machine{}, err
	}
	return machineOf(lines)
}

func machineOf(lines []string) (Machine, error) {
	m := Machine{MemAvailable: Unread, WaitingMemoryAll: Unread, WaitingMemory: Unread, Busy: Unread, Steal: Unread}
	for _, line := range lines {
		name, value, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		var err error
		switch name {
		case "at":
			m.At, err = strconv.ParseInt(value, 10, 64)
		case "mem_available":
			m.MemAvailable, err = strconv.ParseInt(value, 10, 64)
		case "waiting_memory_all":
			m.WaitingMemoryAll, err = strconv.ParseFloat(value, 64)
		case "waiting_memory":
			m.WaitingMemory, err = strconv.ParseFloat(value, 64)
		case "busy":
			m.Busy, err = strconv.ParseFloat(value, 64)
		case "steal":
			m.Steal, err = strconv.ParseFloat(value, 64)
		}
		if err != nil {
			return Machine{}, errors.Wrapf(err, "mycelia said %q, which is no number", line)
		}
	}
	if m.At == 0 {
		return Machine{}, errors.New("mycelia said no time it read the machine at")
	}
	return m, nil
}

// 「[Opus 5.5] ReadProcesses is the largest processes the mycelia at socket last read.」
func ReadProcesses(ctx context.Context, socket string) (Processes, error) {
	lines, err := ask(ctx, socket, "processes")
	if err != nil {
		return Processes{}, err
	}
	return processesOf(lines)
}

// 「[Opus 5.5] A line is `process <pid> resident <n> [swapped <n>] unit <unit> <name>`.」
func processesOf(lines []string) (Processes, error) {
	var held Processes
	for _, line := range lines {
		if at, ok := strings.CutPrefix(line, "at "); ok {
			n, err := strconv.ParseInt(at, 10, 64)
			if err != nil {
				return Processes{}, errors.Wrapf(err, "mycelia said %q, which is no time", line)
			}
			held.At = n
			continue
		}
		rest, ok := strings.CutPrefix(line, "process ")
		if !ok {
			continue
		}
		var p Process
		var err error
		word := func() string {
			w, after, _ := strings.Cut(rest, " ")
			rest = after
			return w
		}
		number := func() int64 {
			n, parseErr := strconv.ParseInt(word(), 10, 64)
			if parseErr != nil && err == nil {
				err = errors.Wrapf(parseErr, "mycelia said %q, whose numbers do not read", line)
			}
			return n
		}
		p.Pid = int(number())
		for rest != "" && err == nil {
			switch word() {
			case "resident":
				p.Resident = number()
			case "swapped":
				p.Swapped = number()
			case "unit":
				p.Unit = word()
				p.Name, rest = rest, ""
			default:
				err = errors.Newf("mycelia said %q, which is no process as it says one", line)
			}
		}
		if err != nil {
			return Processes{}, err
		}
		held.All = append(held.All, p)
	}
	if held.At == 0 {
		return Processes{}, errors.New("mycelia said no time it read the processes at")
	}
	return held, nil
}
