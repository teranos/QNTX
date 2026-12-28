package server

import (
	"testing"

	"github.com/shirou/gopsutil/v3/net"
	"github.com/stretchr/testify/assert"
)

// "mapping this, and knowing where it's spent"
//
// 「[Opus 5.6] The interfaces are q's: the card is what the provider counted, the two tunnels are」
// 「[Opus 5.6] counted apart, and loopback is in neither.」
func TestWhatTheMachineCarriedIsItsCardsAndItsTunnelsApart(t *testing.T) {
	counters := []net.IOCountersStat{
		{Name: "lo", BytesRecv: 102, BytesSent: 102},
		{Name: "ens5", BytesRecv: 238, BytesSent: 107},
		{Name: "wg0", BytesRecv: 22, BytesSent: 24},
		{Name: "tailscale0", BytesRecv: 14, BytesSent: 15},
	}
	interfaces := net.InterfaceStatList{
		{Name: "lo", Flags: []string{"up", "loopback"}},
		{Name: "ens5", Flags: []string{"up", "broadcast", "multicast"}},
		{Name: "wg0", Flags: []string{"up", "pointtopoint"}},
		{Name: "tailscale0", Flags: []string{"up", "pointtopoint", "multicast"}},
	}

	got := carriedBy(counters, interfaces)

	assert.Equal(t, carried{cardIn: 238, cardOut: 107, tunnelIn: 22 + 14, tunnelOut: 24 + 15}, got)
}
