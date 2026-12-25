// 「[Opus 5.6] Package etcdtest counts what a test's etcd was asked, by etcd's own count.」
package etcdtest

import (
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// "It's like our net in and out for QNTX is quite high, and i dont know what it's for when not a lot is being done."

// 「[Opus 5.6] Requests is how many Range and Txn requests the etcd at endpoint says it has begun.」
func Requests(t *testing.T, endpoint string) int {
	t.Helper()
	answer, err := http.Get(endpoint + "/metrics")
	if err != nil {
		t.Fatalf("etcd's metrics: %v", err)
	}
	defer answer.Body.Close()
	said, err := io.ReadAll(answer.Body)
	if err != nil {
		t.Fatalf("etcd's metrics did not read: %v", err)
	}
	total, counted := 0, 0
	for line := range strings.Lines(string(said)) {
		if !strings.HasPrefix(line, "grpc_server_started_total{") || !strings.Contains(line, `grpc_service="etcdserverpb.KV"`) {
			continue
		}
		if !strings.Contains(line, `grpc_method="Range"`) && !strings.Contains(line, `grpc_method="Txn"`) {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(line[strings.LastIndexByte(line, ' '):]))
		if err != nil {
			t.Fatalf("etcd's count did not read: %q: %v", line, err)
		}
		total, counted = total+n, counted+1
	}
	if counted != 2 {
		t.Fatalf("etcd counts %d of Range and Txn, want both", counted)
	}
	return total
}
