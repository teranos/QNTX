package herdr

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/teranos/QNTX/internal/mycelia"
	errors "github.com/teranos/sacred-error"
)

const mib = int64(1) << 20

// 「[Opus 5.5] agentsCore answers terminal.list and terminal.kill as herdr-core does, over」
// 「[Opus 5.5] the terminals it holds; a kill ends the terminal, and is kept in killed.」
type agentsCore struct {
	mu        sync.Mutex
	terminals []Terminal
	killed    []string
	// 「[Opus 5.5] follows answers events.subscribe with a snapshot, and says each status」
	// 「[Opus 5.5] set after on every subscription, as herdr-core does.」
	follows     bool
	subscribers []net.Conn
	seq         int64
}

func (a *agentsCore) serve(t *testing.T) Core {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "hc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "default.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	t.Cleanup(func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		for _, conn := range a.subscribers {
			_ = conn.Close()
		}
	})
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(conn).ReadBytes('\n')
			var call struct {
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			_ = json.Unmarshal(line, &call)
			a.mu.Lock()
			if call.Method == "events.subscribe" && a.follows {
				for i := range a.terminals {
					if a.terminals[i].Address == "" {
						a.terminals[i].Address = a.terminals[i].Name
					}
				}
				a.seq++
				snapshot, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"seq": a.seq, "terminals": a.terminals}})
				_, _ = conn.Write(append(snapshot, '\n'))
				a.subscribers = append(a.subscribers, conn)
				a.mu.Unlock()
				continue
			}
			var result any = map[string]any{}
			switch call.Method {
			case "terminal.list":
				result = map[string]any{"terminals": a.terminals}
			case "terminal.kill":
				name, _ := call.Params["terminal"].(string)
				a.killed = append(a.killed, name)
				for i := range a.terminals {
					if a.terminals[i].Name == name {
						a.terminals[i].State = "finished"
						a.seq++
						said, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "event", "params": map[string]any{
							"type": "finished", "terminal": a.terminals[i].Address, "seq": a.seq, "data": map[string]any{"reason": "killed"}}})
						for _, sub := range a.subscribers {
							_, _ = sub.Write(append(said, '\n'))
						}
					}
				}
			}
			a.mu.Unlock()
			answer, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
			_, _ = conn.Write(append(answer, '\n'))
			_ = conn.Close()
		}
	}()
	return Core{Socket: socket}
}

func (a *agentsCore) wereKilled() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.killed...)
}

func (a *agentsCore) set(name, state string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range a.terminals {
		if a.terminals[i].Name == name {
			a.terminals[i].Status = &Status{State: state}
			a.terminals[i].StatusMS = time.Now().UnixMilli()
			a.seq++
			said, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "event", "params": map[string]any{
				"type": "status", "terminal": a.terminals[i].Address, "seq": a.seq,
				"data": map[string]any{"status": a.terminals[i].Status, "status_ms": a.terminals[i].StatusMS}}})
			for _, conn := range a.subscribers {
				_, _ = conn.Write(append(said, '\n'))
			}
		}
	}
}

// 「[Opus 5.5] agent is a terminal of an agent's session, as the node starts one.」
func agent(name, state string, statusMS int64) Terminal {
	return Terminal{Name: name, State: "live", Labels: map[string]string{"qntx-session": name},
		Status: &Status{State: state}, StatusMS: statusMS}
}

// 「[Opus 5.5] standInMycelia says what the machine has; once an agent is closed, what it」
// 「[Opus 5.5] held is available again. Each reading is a later one.」
type standInMycelia struct {
	mu        sync.Mutex
	available int64
	stalled   float64
	agentHeld int64
	refuse    error
	at        int64
}

func (s *standInMycelia) Machine(context.Context) (mycelia.Machine, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refuse != nil {
		return mycelia.Machine{}, s.refuse
	}
	s.at++
	return mycelia.Machine{At: s.at, MemAvailable: s.available, WaitingMemoryAll: s.stalled, WaitingMemory: s.stalled}, nil
}

func (s *standInMycelia) Processes(context.Context) (mycelia.Processes, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.at++
	return mycelia.Processes{At: time.Now().Unix() + s.at, All: []mycelia.Process{
		{Pid: 428148, Resident: s.agentHeld / 2, Swapped: s.agentHeld / 2, Unit: agentsUnitSaid,
			Name: AgentsClaude + " --model claude-opus-5-5 --effort high"},
		{Pid: 405430, Resident: 403 * mib, Swapped: 435 * mib, Unit: "system.slice/qntx.service", Name: "/usr/local/bin/qntx serve"},
	}}, nil
}

func (s *standInMycelia) give(bytes int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.available += bytes
}

// 「[Opus 5.5] quick makes the waits of a test short, and forgets what an agent was」
// 「[Opus 5.5] measured to hold before it.」
func quick(t *testing.T) {
	t.Helper()
	polls, waits, again := roomPolls, roomWaits, readAfterClose
	roomPolls, roomWaits, readAfterClose = 20*time.Millisecond, 2*time.Second, time.Second
	costSeen.Lock()
	costSeen.bytes = 0
	costSeen.Unlock()
	t.Cleanup(func() { roomPolls, roomWaits, readAfterClose = polls, waits, again })
}

func noted(lines *[]string) func(string) {
	var mu sync.Mutex
	return func(line string) {
		mu.Lock()
		defer mu.Unlock()
		*lines = append(*lines, line)
	}
}

// 「[Opus 5.5] On q on 2026-12-13: 521 MiB available, the room's agent holding 249 MiB.」
func TestAnAgentStartsWhereTwiceWhatOneHoldsIsAvailable(t *testing.T) {
	quick(t)
	held := &agentsCore{terminals: []Terminal{agent("qntx-room", "idle", 1)}}
	core := held.serve(t)
	m := &standInMycelia{available: 521 * mib, agentHeld: 249 * mib}
	var said []string

	if err := Room(context.Background(), core, m, "qntx-new", noted(&said)); err != nil {
		t.Fatal(err)
	}
	if killed := held.wereKilled(); len(killed) != 0 {
		t.Errorf("%v was closed, though another agent fitted", killed)
	}
	if len(said) != 1 || !strings.Contains(said[0], "qntx-new is started") || !strings.Contains(said[0], "521 MiB available") ||
		!strings.Contains(said[0], "249 MiB (the most an agent here was measured to hold)") {
		t.Errorf("what was decided was said as %q", said)
	}
}

// "2 isn’t based on anything when we upgrade the node"
func TestALargerMachineHoldsMoreAgentsWithNobodySayingSo(t *testing.T) {
	quick(t)
	var open []Terminal
	for i := range 12 {
		open = append(open, agent("qntx-"+string(rune('a'+i)), "idle", int64(i)))
	}
	held := &agentsCore{terminals: open}
	core := held.serve(t)
	m := &standInMycelia{available: 8 << 30, agentHeld: 249 * mib}

	if err := Room(context.Background(), core, m, "qntx-new", func(string) {}); err != nil {
		t.Fatal(err)
	}
	if killed := held.wereKilled(); len(killed) != 0 {
		t.Errorf("with 8 GiB available and 12 agents open, %v was closed", killed)
	}
}

func TestTheAgentIdleLongestIsClosedToMakeRoom(t *testing.T) {
	quick(t)
	held := &agentsCore{terminals: []Terminal{
		agent("qntx-answering", "working", 50),
		agent("qntx-idle-long", "idle", 100),
		agent("qntx-done-later", "done", 200),
		agent("qntx-asks", "blocked", 10),
	}}
	core := held.serve(t)
	m := &standInMycelia{available: 300 * mib, agentHeld: 249 * mib}
	var said []string
	closing := noted(&said)

	err := Room(context.Background(), core, m, "qntx-new", func(line string) {
		closing(line)
		if strings.Contains(line, "was closed") {
			m.give(249 * mib)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if killed := held.wereKilled(); strings.Join(killed, ",") != "qntx-idle-long" {
		t.Errorf("closed %v, not the agent idle longest alone", killed)
	}
	if len(said) != 2 || !strings.Contains(said[0], "qntx-idle-long, idle longest, was closed to make room for qntx-new") ||
		!strings.Contains(said[1], "qntx-new is started") {
		t.Errorf("what was decided was said as %q", said)
	}
}

func TestAnAgentAnsweringOrAskingIsNeverClosed(t *testing.T) {
	quick(t)
	roomWaits = 200 * time.Millisecond
	held := &agentsCore{terminals: []Terminal{agent("qntx-answering", "working", 1), agent("qntx-asks", "blocked", 2)}}
	core := held.serve(t)
	m := &standInMycelia{available: 300 * mib, agentHeld: 249 * mib}

	err := Room(context.Background(), core, m, "qntx-new", func(string) {})
	if err == nil || !strings.Contains(err.Error(), "no room was made for qntx-new") {
		t.Errorf("a turn with no room and no idle agent was not refused so: %v", err)
	}
	if killed := held.wereKilled(); len(killed) != 0 {
		t.Errorf("%v was closed while answering or asking", killed)
	}
}

func TestATurnWaitsForAnAgentToFinishThenTakesItsRoom(t *testing.T) {
	quick(t)
	held := &agentsCore{terminals: []Terminal{agent("qntx-answering", "working", 1)}}
	core := held.serve(t)
	m := &standInMycelia{available: 300 * mib, agentHeld: 249 * mib}
	go func() {
		time.Sleep(150 * time.Millisecond)
		held.set("qntx-answering", "idle")
	}()
	var said []string
	closing := noted(&said)

	err := Room(context.Background(), core, m, "qntx-new", func(line string) {
		closing(line)
		if strings.Contains(line, "was closed") {
			m.give(249 * mib)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if killed := held.wereKilled(); strings.Join(killed, ",") != "qntx-answering" {
		t.Errorf("closed %v once it finished, not the agent it waited for", killed)
	}
	if len(said) != 3 || !strings.Contains(said[0], "qntx-new waits for an agent in the agents' core to finish") {
		t.Errorf("what was decided was said as %q", said)
	}
}

func TestAMachineStandingStillOnMemoryHasNoRoomWhateverIsAvailable(t *testing.T) {
	quick(t)
	held := &agentsCore{terminals: []Terminal{agent("qntx-idle", "idle", 1)}}
	core := held.serve(t)
	m := &standInMycelia{available: 8 << 30, agentHeld: 249 * mib, stalled: 0.05}
	closing := func(line string) {
		if strings.Contains(line, "was closed") {
			m.mu.Lock()
			m.stalled = 0
			m.mu.Unlock()
		}
	}

	if err := Room(context.Background(), core, m, "qntx-new", closing); err != nil {
		t.Fatal(err)
	}
	if killed := held.wereKilled(); strings.Join(killed, ",") != "qntx-idle" {
		t.Errorf("with memory standing still 5%% of the time, closed %v", killed)
	}
}

func TestNoAgentStartsOnWhatMyceliaDidNotSay(t *testing.T) {
	quick(t)
	core := (&agentsCore{}).serve(t)

	refused := &standInMycelia{refuse: errors.New("dial unix /root/.local/state/ug/mycelia.sock: connect: no such file or directory")}
	if err := Room(context.Background(), core, refused, "qntx-new", func(string) {}); err == nil ||
		!strings.Contains(err.Error(), "mycelia did not say what the machine has") {
		t.Errorf("an agent started with no mycelia to ask: %v", err)
	}
	before86 := &standInMycelia{available: mycelia.Unread, agentHeld: 249 * mib}
	if err := Room(context.Background(), core, before86, "qntx-new", func(string) {}); err == nil ||
		!strings.Contains(err.Error(), "mycelia#86") {
		t.Errorf("an agent started on a mycelia that says no memory available: %v", err)
	}
}

func TestBeforeAnyAgentWasMeasuredOneIsTakenToHoldTheLargestClaudeCode(t *testing.T) {
	quick(t)
	cost, measured, err := agentCost(mycelia.Processes{At: 1, All: []mycelia.Process{
		{Resident: 321 * mib, Swapped: 27 * mib, Unit: "system.slice/qntx-herdr-core.service", Name: "/root/.qntx/plugins/claude/2.1.322/claude --model claude-opus-5-5"},
		{Resident: 403 * mib, Swapped: 435 * mib, Unit: "system.slice/qntx.service", Name: "/usr/local/bin/qntx serve"},
	}})
	if err != nil || measured || cost != 348*mib {
		t.Errorf("an agent is taken to hold %d MiB (measured %v): %v", cost>>20, measured, err)
	}
	if _, _, err := agentCost(mycelia.Processes{At: 1}); err == nil {
		t.Error("what an agent holds was said with no Claude Code on the machine")
	}
}

// 「[Opus 5.5] On q on 2026-12-13 the room's agent was started at 08:15:04 for the owner's」
// 「[Opus 5.5] turn, sat idle as Claude Code does before it is said to, and relieve closed it」
// 「[Opus 5.5] at 08:15:11: "ended in herdr-core before its turn did".」
func TestAnAgentIsNotClosedAsIdleBeforeItAnsweredWhatItWasSaid(t *testing.T) {
	quick(t)
	starting := agent("qntx-starting", "idle", 10)
	starting.Labels[SentLabel] = "0"
	said := agent("qntx-said", "idle", 10)
	said.Labels[SentLabel] = "20"
	answered := agent("qntx-answered", "idle", 40)
	answered.Labels[SentLabel] = "30"
	held := &agentsCore{terminals: []Terminal{starting, said, answered}}
	core := held.serve(t)
	m := &standInMycelia{available: 100 * mib, agentHeld: 249 * mib, stalled: 0.0361}

	closed, _, err := Relieve(context.Background(), core, m)
	if err != nil || closed != "qntx-answered" {
		t.Errorf("relieved %q: %v", closed, err)
	}
	if closed, _, err := Relieve(context.Background(), core, m); err != nil || closed != "" {
		t.Errorf("relieved %q, which has not answered what it was said: %v", closed, err)
	}
	if killed := held.wereKilled(); strings.Join(killed, ",") != "qntx-answered" {
		t.Errorf("closed %v", killed)
	}
}

func TestRelievingClosesTheIdlestOnlyWhileMemoryStandsStill(t *testing.T) {
	quick(t)
	held := &agentsCore{terminals: []Terminal{agent("qntx-answering", "working", 1), agent("qntx-idle", "idle", 5)}}
	core := held.serve(t)
	m := &standInMycelia{available: 100 * mib, agentHeld: 249 * mib, stalled: 0.004}

	if closed, _, err := Relieve(context.Background(), core, m); err != nil || closed != "" {
		t.Fatalf("relieved %q below the stall: %v", closed, err)
	}
	m.stalled = 0.03
	closed, why, err := Relieve(context.Background(), core, m)
	if err != nil || closed != "qntx-idle" || !strings.Contains(why, "3.00%") {
		t.Errorf("relieved %q (%s): %v", closed, why, err)
	}
	if killed := held.wereKilled(); strings.Join(killed, ",") != "qntx-idle" {
		t.Errorf("closed %v", killed)
	}
}

// "In terms of making a big push on the herdr-core phases work."
//
// 「[Opus 5.5] A turn that waits for an agent to finish hears it finish on the core's feed,」
// 「[Opus 5.5] and takes its room then: not at its next look, which here is a minute away.」
func TestATurnWaitingHearsTheAgentFinishOnTheFeed(t *testing.T) {
	quick(t)
	roomPolls, roomWaits = time.Minute, 10*time.Second
	held := &agentsCore{terminals: []Terminal{agent("qntx-answering", "working", 1)}, follows: true}
	core := held.serve(t)
	heldUntil(t, FeedOf(core), func(ts []Terminal, err error) bool { return err == nil && len(ts) == 1 })
	m := &standInMycelia{available: 300 * mib, agentHeld: 249 * mib}
	go func() {
		time.Sleep(200 * time.Millisecond)
		held.set("qntx-answering", "idle")
	}()
	started := time.Now()
	err := Room(context.Background(), core, m, "qntx-new", func(line string) {
		if strings.Contains(line, "was closed") {
			m.give(249 * mib)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(started); took > 5*time.Second {
		t.Errorf("the turn took its room %s after the agent finished, not as the feed said it", took)
	}
	if killed := held.wereKilled(); strings.Join(killed, ",") != "qntx-answering" {
		t.Errorf("closed %v once it finished, not the agent it waited for", killed)
	}
}
