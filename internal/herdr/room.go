package herdr

// "2 isn’t based on anything when we upgrade the node"
//
// 「[Opus 5.5] How many agents the agents' core holds open is said by the machine, as」
// 「[Opus 5.5] mycelia reads it, and by what an agent was measured to hold: no number of」
// 「[Opus 5.5] agents is kept here, so a larger machine holds more without anyone saying so.」

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/teranos/QNTX/internal/mycelia"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.5] agentsUnitSaid is the agents' core's unit as the kernel names it to mycelia.」
var agentsUnitSaid = "system.slice/" + AgentsUnit + ".service"

// 「[Opus 5.5] Stalled is the part of the time in which every task with work stood still on」
// 「[Opus 5.5] memory, at or above which the machine has no room for another agent and」
// 「[Opus 5.5] gives back one that sits idle. A part of the time means the same on any」
// 「[Opus 5.5] machine, as a number of agents does not.」
var Stalled = 0.01

// 「[Opus 5.5] roomWaits is how long a turn waits for an agent to finish when none is idle.」
var roomWaits = time.Hour

// 「[Opus 5.5] roomPolls is how often it looks again while it waits.」
var roomPolls = 5 * time.Second

// 「[Opus 5.5] readAfterClose is how long mycelia is given to read the processes again」
// 「[Opus 5.5] once an agent was closed: it reads them every fifteen seconds (machine.d).」
var readAfterClose = 45 * time.Second

// 「[Opus 5.5] Mycelia is what the room is decided from: the machine and its processes.」
type Mycelia interface {
	Machine(context.Context) (mycelia.Machine, error)
	Processes(context.Context) (mycelia.Processes, error)
}

// 「[Opus 5.5] MyceliaAt is the mycelia answering at socket.」
type MyceliaAt string

func (m MyceliaAt) Machine(ctx context.Context) (mycelia.Machine, error) {
	return mycelia.ReadMachine(ctx, string(m))
}

func (m MyceliaAt) Processes(ctx context.Context) (mycelia.Processes, error) {
	return mycelia.ReadProcesses(ctx, string(m))
}

// 「[Opus 5.5] costSeen is the most an agent in the agents' core was measured to hold,」
// 「[Opus 5.5] resident and swapped out together, since this process started.」
var costSeen struct {
	sync.Mutex
	bytes int64
}

// 「[Opus 5.5] agentCost is what one agent is taken to hold: the most one in the agents'」
// 「[Opus 5.5] core was measured to; before any was, the largest Claude Code mycelia sees on」
// 「[Opus 5.5] the machine at all. measured says which.」
func agentCost(held mycelia.Processes) (cost int64, measured bool, err error) {
	costSeen.Lock()
	defer costSeen.Unlock()
	largest := int64(0)
	for _, p := range held.All {
		if p.Unit == agentsUnitSaid && strings.HasPrefix(p.Name, AgentsClaude) && p.Held() > costSeen.bytes {
			costSeen.bytes = p.Held()
		}
		if program, _, _ := strings.Cut(p.Name, " "); filepath.Base(program) == "claude" && p.Held() > largest {
			largest = p.Held()
		}
	}
	if costSeen.bytes > 0 {
		return costSeen.bytes, true, nil
	}
	if largest > 0 {
		return largest, false, nil
	}
	return 0, false, errors.New("mycelia sees no Claude Code on this machine, so what an agent holds is not known")
}

// 「[Opus 5.5] reading is what one decision was made from, said whole in what is logged.」
type reading struct {
	available int64
	cost      int64
	measured  bool
	stalled   float64
}

func (r reading) String() string {
	cost := "the largest Claude Code on the machine"
	if r.measured {
		cost = "the most an agent here was measured to hold"
	}
	return fmt.Sprintf("mycelia says %d MiB available and every task stood still on memory %.2f%% of the time; an agent holds %d MiB (%s)",
		r.available>>20, r.stalled*100, r.cost>>20, cost)
}

// 「[Opus 5.5] read is what mycelia says now. A machine whose memory available mycelia」
// 「[Opus 5.5] does not say is no machine room is decided on.」
func read(ctx context.Context, m Mycelia) (reading, int64, error) {
	machine, err := m.Machine(ctx)
	if err != nil {
		return reading{}, 0, errors.Wrap(err, "mycelia did not say what the machine has, so no agent is started")
	}
	if machine.MemAvailable == mycelia.Unread {
		return reading{}, 0, errors.New("mycelia does not say what memory is available (Ground-Institute/mycelia#86), so no agent is started")
	}
	held, err := m.Processes(ctx)
	if err != nil {
		return reading{}, 0, errors.Wrap(err, "mycelia did not say what runs on the machine, so no agent is started")
	}
	cost, measured, err := agentCost(held)
	if err != nil {
		return reading{}, 0, err
	}
	stalled := machine.WaitingMemoryAll
	if stalled == mycelia.Unread {
		stalled = 0
	}
	return reading{available: machine.MemAvailable, cost: cost, measured: measured, stalled: stalled}, held.At, nil
}

// 「[Opus 5.5] fits is whether one more agent fits: what it holds is available, and as much」
// 「[Opus 5.5] again is left after it, and nothing stands still on memory.」
func (r reading) fits() bool {
	return r.stalled < Stalled && r.available >= 2*r.cost
}

// 「[Opus 5.5] idlest is the agent in the core that sat idle longest, other than but: one」
// 「[Opus 5.5] answering, or waiting on a person, is never it. False when there is none.」
func idlest(terminals []Terminal, but string) (Terminal, bool) {
	var found Terminal
	ok := false
	for _, t := range terminals {
		if t.State != "live" || t.Name == but || t.Labels["qntx-session"] == "" || t.Status == nil {
			continue
		}
		if t.Status.State != "idle" && t.Status.State != "done" || !answered(t) {
			continue
		}
		if !ok || t.StatusMS < found.StatusMS {
			found, ok = t, true
		}
	}
	return found, ok
}

// 「[Opus 5.5] SentLabel is the label a turn keeps on its agent's terminal: when it was said」
// 「[Opus 5.5] there, in unix milliseconds, and 0 from the agent's start until it is said.」
const SentLabel = "qntx-sent"

// 「[Opus 5.5] answered is whether the agent's status changed after its turn was said, so」
// 「[Opus 5.5] an idle agent is idle after answering. On q on 2026-12-13 the room's agent」
// 「[Opus 5.5] was started at 08:15:04, sat idle as Claude Code does before it is said to,」
// 「[Opus 5.5] and was closed as idle longest at 08:15:11, with the owner's turn unsaid.」
// 「[Opus 5.5] One started before the label has none, and is taken as answered.」
func answered(t Terminal) bool {
	sent, labelled := t.Labels[SentLabel]
	if !labelled {
		return true
	}
	ms, err := strconv.ParseInt(sent, 10, 64)
	return err == nil && ms > 0 && t.StatusMS > ms
}

// 「[Opus 5.5] closeAgent ends the agent's terminal and waits until the core says it ended.」
// 「[Opus 5.5] Its conversation stays where Claude Code wrote it, and its next turn resumes it.」
func closeAgent(ctx context.Context, core Core, name string) error {
	if err := core.Call(ctx, "terminal.kill", map[string]any{"terminal": name}, nil); err != nil {
		return errors.Wrapf(err, "the agent %s was not closed", name)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		terminals, err := core.Heard(ctx)
		if err != nil {
			return err
		}
		live := false
		for _, t := range terminals {
			if t.Name == name && t.State == "live" {
				live = true
			}
		}
		if !live {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.Newf("the agent %s was asked to close and still runs after 30s", name)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// 「[Opus 5.5] readAgain waits for mycelia to read the processes after since, so what was」
// 「[Opus 5.5] closed is no longer counted.」
func readAgain(ctx context.Context, m Mycelia, since int64) {
	deadline := time.Now().Add(readAfterClose)
	for time.Now().Before(deadline) {
		if held, err := m.Processes(ctx); err == nil && held.At > since {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(roomPolls):
		}
	}
}

// 「[Opus 5.5] Room makes room in the core for the agent name is to start as: when one more」
// 「[Opus 5.5] does not fit, the agent that sat idle longest is closed and mycelia asked」
// 「[Opus 5.5] again; when none sits idle, the turn waits for one, up to roomWaits. said is」
// 「[Opus 5.5] told each decision and what it was made from.」
func Room(ctx context.Context, core Core, m Mycelia, name string, said func(string)) error {
	deadline := time.Now().Add(roomWaits)
	waited := false
	for {
		// 「[Opus 5.5] Taken before the core is read, so no change after it is missed.」
		changed := FeedOf(core).Changed()
		r, at, err := read(ctx, m)
		if err != nil {
			return err
		}
		if r.fits() {
			said(fmt.Sprintf("%s is started in the agents' core: %s", name, r))
			return nil
		}
		terminals, err := core.Heard(ctx)
		if err != nil {
			return err
		}
		if idle, ok := idlest(terminals, name); ok {
			if err := closeAgent(ctx, core, idle.Name); err != nil {
				return err
			}
			said(fmt.Sprintf("%s, idle longest, was closed to make room for %s: %s", idle.Name, name, r))
			readAgain(ctx, m, max(at, time.Now().Unix()))
			continue
		}
		if time.Now().After(deadline) {
			return errors.Newf("no room was made for %s in the agents' core within %s, and no agent there sat idle: %s", name, roomWaits, r)
		}
		if !waited {
			said(fmt.Sprintf("%s waits for an agent in the agents' core to finish: %s", name, r))
			waited = true
		}
		// "In terms of making a big push on the herdr-core phases work."
		//
		// 「[Opus 5.5] An agent that finishes is heard on the core's feed as it does, and looked」
		// 「[Opus 5.5] at then (herdr phase 4); what the machine has is looked at again in」
		// 「[Opus 5.5] roomPolls as well, as mycelia reads it apart from the core.」
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		case <-time.After(roomPolls):
		}
	}
}

// 「[Opus 5.5] Relieve gives back the agent that sat idle longest while memory stands still,」
// 「[Opus 5.5] with nobody starting one: what Room let in is corrected by what the machine」
// 「[Opus 5.5] does after. closed is the agent it closed, or none.」
func Relieve(ctx context.Context, core Core, m Mycelia) (closed string, why string, err error) {
	machine, err := m.Machine(ctx)
	if err != nil {
		return "", "", errors.Wrap(err, "mycelia did not say what the machine has")
	}
	if machine.WaitingMemoryAll == mycelia.Unread || machine.WaitingMemoryAll < Stalled {
		return "", "", nil
	}
	terminals, err := core.Heard(ctx)
	if err != nil {
		return "", "", err
	}
	idle, ok := idlest(terminals, "")
	if !ok {
		return "", "", nil
	}
	if err := closeAgent(ctx, core, idle.Name); err != nil {
		return "", "", err
	}
	return idle.Name, fmt.Sprintf("every task stood still on memory %.2f%% of the time", machine.WaitingMemoryAll*100), nil
}
