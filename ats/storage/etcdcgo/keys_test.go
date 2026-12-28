//go:build cgo && rustetcd

package etcdcgo

import (
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"
)

// 「[Opus 5.5] openKeys is keys under a prefix no other test touches.」
func openKeys(t *testing.T) *Keys {
	t.Helper()
	prefix := fmt.Sprintf("/keys-go/%d_%d/", os.Getpid(), time.Now().UnixNano())
	keys, err := OpenKeys(endpoint(t), prefix)
	if err != nil {
		t.Fatalf("OpenKeys at %s: %v", prefix, err)
	}
	t.Cleanup(keys.Close)
	return keys
}

// 「[Opus 5.5] What is set is what the prefix holds: what is left out of it is gone.」
func TestKeysHoldWhatIsSet(t *testing.T) {
	keys := openKeys(t)
	first := map[string][]byte{"did:key:a": []byte(`{"to":"A"}`), "did:key:b": []byte(`{"to":"B"}`)}
	if err := keys.Set(first, UntilTakenOut); err != nil {
		t.Fatalf("Set: %v", err)
	}
	held, err := keys.Held()
	if err != nil {
		t.Fatalf("Held: %v", err)
	}
	if !reflect.DeepEqual(held, first) {
		t.Fatalf("held %q, want %q", held, first)
	}

	then := map[string][]byte{"did:key:a": []byte(`{"to":"A2"}`)}
	if err := keys.Set(then, UntilTakenOut); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if held, _ = keys.Held(); !reflect.DeepEqual(held, then) {
		t.Fatalf("held %q, want %q", held, then)
	}
}

// 「[Opus 5.5] What crosses to Rust as JSON is UTF-8: a name or a value that is not
// 「[Opus 5.5] would arrive changed and be said as set, so it is refused (CodeRabbit on #1768).」」
func TestKeysRefuseWhatIsNotUTF8(t *testing.T) {
	keys := openKeys(t)
	if err := keys.Set(map[string][]byte{"a": {0xff}}, UntilTakenOut); err == nil {
		t.Fatal("a value that is not UTF-8 was said as set")
	}
	if err := keys.Set(map[string][]byte{string([]byte{0xff}): []byte("{}")}, UntilTakenOut); err == nil {
		t.Fatal("a name that is not UTF-8 was said as set")
	}
	if held, err := keys.Held(); err != nil || len(held) != 0 {
		t.Fatalf("held %q (%v) after two refused sets, want nothing", held, err)
	}
}

func TestKeysAtAPrefixThatIsNotOneAreRefused(t *testing.T) {
	if _, err := OpenKeys(endpoint(t), "collected"); err == nil {
		t.Fatal("OpenKeys took a prefix that does not start and end at /")
	}
}

// "lease based node presence ?"
// 「[Opus 5.5] A name held present through the FFI is there under its lease, renewed under」
// 「[Opus 5.5] the same one, and gone once its holder leaves.」
func TestANameIsPresentUntilItsHolderLeaves(t *testing.T) {
	keys := openKeys(t)
	lease, err := keys.Present("l", []byte(`{"did":"did:key:l"}`), 30, 0)
	if err != nil {
		t.Fatalf("Present: %v", err)
	}
	if lease == 0 {
		t.Fatal("no lease was answered")
	}
	again, err := keys.Present("l", []byte(`{"did":"did:key:l"}`), 30, lease)
	if err != nil || again != lease {
		t.Fatalf("renewed under %d, %v; want %d", again, err, lease)
	}
	held, err := keys.Held()
	if err != nil || string(held["l"]) != `{"did":"did:key:l"}` {
		t.Fatalf("held %q, %v", held, err)
	}
	if err := keys.Absent(lease); err != nil {
		t.Fatalf("Absent: %v", err)
	}
	held, err = keys.Held()
	if err != nil || len(held) != 0 {
		t.Fatalf("after leaving, held %q, %v", held, err)
	}
}

// "--> work get's placed into etcd"
// "can't and etcd key's be made to evict in like an hour after it's key is set to certain value"
// "and/or also evict if it's key value hasn't been changed since like three hours?"
// 「[Fable 5.2] The swaps the node's backlog makes (server/github_backlog_etcd.go), with seconds」
// 「[Fable 5.2] where it has hours: a key is put only while etcd does not hold it; a key changed」
// 「[Fable 5.2] at the revision it was read at takes a time of its own and outlives the time it」
// 「[Fable 5.2] was placed with; one changed at a revision it is no longer at is not written; and」
// 「[Fable 5.2] etcd itself deletes the key once its time is over.」
func TestAKeyGoesByItselfATimeAfterItLastChanged(t *testing.T) {
	prefix := fmt.Sprintf("/keys-go/%d_%d/", os.Getpid(), time.Now().UnixNano())
	keys, err := OpenKeys(endpoint(t), prefix)
	if err != nil {
		t.Fatalf("OpenKeys at %s: %v", prefix, err)
	}
	t.Cleanup(keys.Close)
	key := prefix + "github-job/7"
	held := func() (string, int64) {
		t.Helper()
		read, err := keys.Read(key)
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		return string(read[key].Value), read[key].Revision
	}

	placedAt := time.Now()
	placed, err := keys.Swap(map[string]int64{key: 0}, map[string][]byte{key: []byte(`{"name":"first"}`)}, nil, For(3*time.Second))
	if err != nil || !placed {
		t.Fatalf("a key etcd does not hold was not placed: %v, %v", placed, err)
	}
	placed, err = keys.Swap(map[string]int64{key: 0}, map[string][]byte{key: []byte(`{"name":"second"}`)}, nil, For(3*time.Second))
	if err != nil || placed {
		t.Fatalf("a key that stands was placed again: %v, %v", placed, err)
	}
	value, revision := held()
	if value != `{"name":"first"}` {
		t.Fatalf("the key holds %q, want what was placed first", value)
	}

	tried := value + "\ntrying a-machine 1800000000"
	changed, err := keys.Swap(map[string]int64{key: revision}, map[string][]byte{key: []byte(tried)}, nil, For(60*time.Second))
	if err != nil || !changed {
		t.Fatalf("the key was not changed at the revision it was read at: %v, %v", changed, err)
	}
	stale, err := keys.Swap(map[string]int64{key: revision}, map[string][]byte{key: []byte("another's")}, nil, For(60*time.Second))
	if err != nil || stale {
		t.Fatalf("the key was changed at a revision it is no longer at: %v, %v", stale, err)
	}

	// 「[Fable 5.2] Past the 3 seconds it was placed with: its time started over when it changed.」
	time.Sleep(time.Until(placedAt.Add(7 * time.Second)))
	value, revision = held()
	if value != tried {
		t.Fatalf("7 s after it was placed for 3 s and changed for 60 s, the key holds %q, want %q", value, tried)
	}

	concluded, err := keys.Swap(map[string]int64{key: revision}, map[string][]byte{key: []byte(tried + "\ndone success")}, nil, For(3*time.Second))
	if err != nil || !concluded {
		t.Fatalf("the key was not concluded: %v, %v", concluded, err)
	}
	if value, _ = held(); value != tried+"\ndone success" {
		t.Fatalf("concluded, the key holds %q", value)
	}
	concludedAt := time.Now()
	for {
		if _, revision = held(); revision == 0 {
			break
		}
		if time.Since(concludedAt) > 30*time.Second {
			t.Fatalf("30 s after it was concluded for 3 s, etcd still holds the key")
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Logf("etcd deleted the key %s after it was concluded for 3 s", time.Since(concludedAt).Round(100*time.Millisecond))
}
