//go:build cgo && rustetcd

package server

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/ats/storage/etcdcgo"
	appcfg "github.com/teranos/QNTX/internal/config"
)

// "also bring in etcd"
// 「[Opus 5.6] What a machine puts at /sent/ is read, and what it may send stands at /limit/ where it reads it.」
func TestTheMachineReadsItsLimitWhereItSaysWhatItSent(t *testing.T) {
	endpoint := os.Getenv("QNTX_ETCD_ENDPOINT")
	require.NotEmpty(t, endpoint, "QNTX_ETCD_ENDPOINT names no etcd; run under scripts/with-etcd.sh")
	t.Setenv("HOME", t.TempDir())
	appcfg.Reset()
	t.Cleanup(appcfg.Reset)
	keys, err := etcdcgo.OpenKeys(endpoint, machineSentPrefix)
	require.NoError(t, err)
	t.Cleanup(keys.Close)
	machine := fmt.Sprintf("test_%d_%d", os.Getpid(), time.Now().UnixNano())
	put, err := keys.Swap(nil, map[string][]byte{machineSentPrefix + machine: []byte("said")}, nil, etcdcgo.For(time.Minute))
	require.NoError(t, err)
	require.True(t, put)

	keeper := machinesAtEtcd(endpoint)
	sent, err := keeper.sent()
	require.NoError(t, err)
	require.Equal(t, "said", string(sent[machine]))
	require.NoError(t, keeper.limit(machine, []byte("may")))
	limits, err := keeper.limits()
	require.NoError(t, err)
	require.Equal(t, "may", string(limits[machine]))
}
