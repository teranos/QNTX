package server

import (
	"path/filepath"
	"slices"
	"time"

	"github.com/shirou/gopsutil/v3/disk"
	"github.com/shirou/gopsutil/v3/mem"
	"github.com/shirou/gopsutil/v3/net"

	"github.com/teranos/QNTX/internal/measure"
	"github.com/teranos/QNTX/pulse/async"
)

// hostGaugeInterval is how often the node looks at the machine under it. The
// same minute qntx.store.unsent is taken on, and far longer than the second
// cpu.Percent spends sampling.
const hostGaugeInterval = time.Minute

// startHostGauges records what the machine has left: processor, memory, disk
// and network. The node already read the first two every ten seconds to decide
// how fast watchers may fire, and kept none of it.
func (s *QNTXServer) startHostGauges() {
	s.wg.Go("server.hostGauges", func() {
		ticker := time.NewTicker(hostGaugeInterval)
		defer ticker.Stop()

		// The first reading has nothing to subtract from, so it sets the
		// baseline and says nothing about the network or swap.
		lastNet, lastAt := s.hostNetCounters()
		_, swapIn, swapOut, swapAt := s.hostSwapCounters()

		for {
			select {
			case <-s.ctx.Done():
				return
			case <-ticker.C:
				s.gaugeHostPressure()
				s.gaugeHostDisk()
				lastNet, lastAt = s.gaugeHostNet(lastNet, lastAt)
				swapIn, swapOut, swapAt = s.gaugeHostSwap(swapIn, swapOut, swapAt)
			}
		}
	})
}

// gaugeHostPressure records processor and memory. GetPressure answers -1 for
// either one it could not read, and a -1 on a graph is a lie about a quiet
// machine, so an unreadable number is left unrecorded.
func (s *QNTXServer) gaugeHostPressure() {
	mem, cpu := async.GetPressure()
	if mem >= 0 {
		measure.Gauge(measure.HostMemory, mem)
	}
	if cpu >= 0 {
		measure.Gauge(measure.HostCPU, cpu)
	}
	if mem < 0 || cpu < 0 {
		s.logger.Warnw("The machine under the node did not answer",
			"memory_percent", mem, "cpu_percent", cpu)
	}
}

// gaugeHostDisk records the filesystem the operational database sits on. That
// is the one that stops the node when it fills, whatever else is mounted.
func (s *QNTXServer) gaugeHostDisk() {
	if s.dbPath == "" {
		return
	}

	usage, err := disk.Usage(filepath.Dir(s.dbPath))
	if err != nil {
		s.logger.Warnw("The filesystem holding the database did not answer",
			"path", filepath.Dir(s.dbPath), "error", err)
		return
	}
	measure.Gauge(measure.HostDisk, usage.UsedPercent)
}

// "It's like our net in and out for QNTX is quite high, and i dont know what it's for when not a lot is being done."
// "mapping this, and knowing where it's spent"
//
// 「[Opus 5.6] carried is what the machine's interfaces have carried since boot, by what they are: its」
// 「[Opus 5.6] cards, and the tunnels that run over them. What a tunnel carries its card carries too, wrapped,」
// 「[Opus 5.6] and what loopback carries never leaves the machine. All of them summed was more than the」
// 「[Opus 5.6] provider counted: on q, 376 GB since boot where its card had taken in 238.」
type carried struct {
	cardIn, cardOut, tunnelIn, tunnelOut uint64
}

// 「[Opus 5.6] carriedBy sorts each interface's totals by its flags: point to point is a tunnel (wg0,」
// 「[Opus 5.6] tailscale0, utun), loopback is neither, and every other one is a card.」
func carriedBy(counters []net.IOCountersStat, interfaces net.InterfaceStatList) carried {
	flags := map[string][]string{}
	for _, each := range interfaces {
		flags[each.Name] = each.Flags
	}
	var c carried
	for _, each := range counters {
		of := flags[each.Name]
		switch {
		case slices.Contains(of, "loopback"):
		case slices.Contains(of, "pointtopoint"):
			c.tunnelIn += each.BytesRecv
			c.tunnelOut += each.BytesSent
		default:
			c.cardIn += each.BytesRecv
			c.cardOut += each.BytesSent
		}
	}
	return c
}

// 「[Opus 5.6] hostNetCounters reads the totals the interfaces have carried since boot.」
// A read that failed answers a zero time, which is what tells the next
// difference it has nothing to subtract from.
func (s *QNTXServer) hostNetCounters() (carried, time.Time) {
	counters, err := net.IOCounters(true)
	if err != nil || len(counters) == 0 {
		s.logger.Warnw("The network interfaces did not answer",
			"error", err, "counters", len(counters))
		return carried{}, time.Time{}
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		s.logger.Warnw("The network interfaces did not say what they are", "error", err)
		return carried{}, time.Time{}
	}
	return carriedBy(counters, interfaces), time.Now()
}

// gaugeHostNet records bytes a second since the last reading and returns the
// 「[Opus 5.6] new one. Counters reset when the host reboots or an interface comes up again,」
// 「[Opus 5.6] so a total that went backwards is a start over, not traffic.」
func (s *QNTXServer) gaugeHostNet(last carried, lastAt time.Time) (carried, time.Time) {
	now, at := s.hostNetCounters()
	if at.IsZero() {
		return last, lastAt
	}
	seconds := at.Sub(lastAt).Seconds()
	if lastAt.IsZero() || seconds <= 0 {
		return now, at
	}
	rate := func(name string, was, is uint64) {
		if is >= was {
			measure.Gauge(name, float64(is-was)/seconds)
		}
	}
	rate(measure.HostNetIn, last.cardIn, now.cardIn)
	rate(measure.HostNetOut, last.cardOut, now.cardOut)
	rate(measure.HostNetTunnelIn, last.tunnelIn, now.tunnelIn)
	rate(measure.HostNetTunnelOut, last.tunnelOut, now.tunnelOut)
	return now, at
}

// hostSwapCounters reads how full swap is and what the kernel has moved
// through it since boot. A machine with no swap answers zeroes, which is the
// truth about it.
func (s *QNTXServer) hostSwapCounters() (used float64, in, out uint64, at time.Time) {
	swap, err := mem.SwapMemory()
	if err != nil {
		s.logger.Warnw("Swap did not answer", "error", err)
		return 0, 0, 0, time.Time{}
	}
	return swap.UsedPercent, swap.Sin, swap.Sout, time.Now()
}

// gaugeHostSwap records how full swap is and how fast pages move through it.
// Swap that is full and still costs nothing; swap being read back is the
// machine out of memory, and only the rate tells the two apart.
func (s *QNTXServer) gaugeHostSwap(lastIn, lastOut uint64, lastAt time.Time) (uint64, uint64, time.Time) {
	used, in, out, now := s.hostSwapCounters()
	if now.IsZero() {
		return lastIn, lastOut, lastAt
	}
	measure.Gauge(measure.HostSwap, used)

	if lastAt.IsZero() || in < lastIn || out < lastOut {
		return in, out, now
	}

	seconds := now.Sub(lastAt).Seconds()
	if seconds <= 0 {
		return in, out, now
	}

	measure.Gauge(measure.HostSwapIn, float64(in-lastIn)/seconds)
	measure.Gauge(measure.HostSwapOut, float64(out-lastOut)/seconds)
	return in, out, now
}
