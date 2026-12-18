package mycelia

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 「[Opus 5.5] What q's mycelia answered `machine` on 2026-12-13 04:25, with the line」
// 「[Opus 5.5] Ground-Institute/mycelia#86 adds.」
const qMachine = `at 1797135913
load 1.47
busy 0.4358
waiting_cpu 0.1925
waiting_memory 0.0011
waiting_memory_all 0.0007
waiting_disk 0.0454
waiting_disk_all 0.0283
mem_free 105717760
mem_available 533561344
swap_used 1546231808
swap_out_rate 0.0
connected 1`

func TestWhatMyceliaSaysOfTheMachineReads(t *testing.T) {
	m, err := machineOf(strings.Split(qMachine, "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if m.At != 1797135913 || m.MemAvailable != 533561344 || m.WaitingMemoryAll != 0.0007 || m.WaitingMemory != 0.0011 {
		t.Errorf("the machine reads as %+v", m)
	}
}

// 「[Opus 5.5] What q's mycelia answered `machine` on 2026-12-16 21:49, with the steal」
// 「[Opus 5.5] Ground-Institute/mycelia#95 adds.」
const qMachineStolen = `at 1797457747
load 0.15
busy 0.0508
steal 0.0169
waiting_cpu 0.0145
waiting_memory 0.0000
waiting_memory_all 0.0000
waiting_disk 0.0108
waiting_disk_all 0.0104
mem_free 68231168
mem_available 879341568
swap_used 799367168
swap_out_rate 0.0
disk_free 22161145856
disk_at 1797457462
disk_read_rate 1673391
disk_write_rate 119469
net_in_rate 55773
net_out_rate 158341
connected 1`

// "it was the resource aware part that was really like, important here"
func TestWhatMyceliaSaysOfWorkAndStealReads(t *testing.T) {
	m, err := machineOf(strings.Split(qMachineStolen, "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if m.Busy != 0.0508 || m.Steal != 0.0169 {
		t.Errorf("busy and steal read as %v and %v", m.Busy, m.Steal)
	}
	// 「[Opus 5.5] A mycelia from before #95, and a Mac's, say no steal.」
	before, err := machineOf(strings.Split(qMachine, "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if before.Steal != Unread || before.Busy != 0.4358 {
		t.Errorf("no steal was said, and the machine reads as %+v", before)
	}
}

// 「[Opus 5.5] A mycelia from before #86, and a Mac's, say no memory available.」
func TestAMachineWithNoMemoryAvailableSaidReadsAsUnread(t *testing.T) {
	m, err := machineOf(strings.Split(strings.Replace(qMachine, "mem_available 533561344\n", "", 1), "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if m.MemAvailable != Unread {
		t.Errorf("no memory available was said, and it reads as %d", m.MemAvailable)
	}
	if _, err := machineOf([]string{"mycelia has not read the machine yet"}); err == nil {
		t.Error("a machine never read reads as one")
	}
}

// 「[Opus 5.5] What q's mycelia answered `processes` on 2026-12-13 04:25, cut to three.」
const qProcesses = `at 1797135908
process 405430 resident 403238912 swapped 435326976 unit system.slice/qntx.service /usr/local/bin/qntx serve
process 428148 resident 138747904 swapped 110391296 unit system.slice/qntx-hc-herdr-core.service /usr/local/libexec/qntx/claude --model claude-opus-5-5 --effort high --permission-mode dontAsk --allowedTools Bash,Read,Edit,Wr
process 1289 resident 43630592 unit - /opt/etcd/result/bin/etcd --name q`

func TestWhatMyceliaSaysOfTheProcessesReads(t *testing.T) {
	held, err := processesOf(strings.Split(qProcesses, "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if held.At != 1797135908 || len(held.All) != 3 {
		t.Fatalf("the processes read as %+v", held)
	}
	agent := held.All[1]
	if agent.Pid != 428148 || agent.Held() != 138747904+110391296 || agent.Unit != "system.slice/qntx-hc-herdr-core.service" ||
		!strings.HasPrefix(agent.Name, "/usr/local/libexec/qntx/claude --model claude-opus-5-5") {
		t.Errorf("the agent reads as %+v", agent)
	}
	if etcd := held.All[2]; etcd.Swapped != 0 || etcd.Unit != "-" || etcd.Name != "/opt/etcd/result/bin/etcd --name q" {
		t.Errorf("a process with no swap said reads as %+v", etcd)
	}
}

// 「[Opus 5.5] mycelia reads what is asked until the asker stops writing, and answers.」
func TestMyceliaIsAskedOnItsSocket(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "ug")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "mycelia.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	asked := make(chan string, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		verb, _ := io.ReadAll(conn)
		asked <- string(verb)
		_, _ = conn.Write([]byte("200\n" + qMachine))
	}()

	m, err := ReadMachine(context.Background(), socket)
	if err != nil {
		t.Fatal(err)
	}
	if got := <-asked; got != "machine\n" {
		t.Errorf("mycelia was asked %q", got)
	}
	if m.MemAvailable != 533561344 {
		t.Errorf("the machine reads as %+v", m)
	}
}

func TestWhatMyceliaRefusesIsSaid(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "ug")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "mycelia.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = io.ReadAll(conn)
		_, _ = conn.Write([]byte("0\nmycelia has not read the processes yet"))
	}()

	if _, err := ReadProcesses(context.Background(), socket); err == nil || !strings.Contains(err.Error(), "has not read the processes yet") {
		t.Errorf("mycelia's refusal was not said: %v", err)
	}
	if _, err := ReadMachine(context.Background(), filepath.Join(dir, "none.sock")); err == nil || !strings.Contains(err.Error(), "was not reached") {
		t.Errorf("a mycelia that is not there was taken as answering: %v", err)
	}
}

func TestTheNodesMyceliaIsItsUsersOwn(t *testing.T) {
	if got := Socket("/root"); got != "/root/.local/state/ug/mycelia.sock" {
		t.Errorf("mycelia is asked at %s", got)
	}
}
