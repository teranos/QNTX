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
	if err := keys.Set(first); err != nil {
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
	if err := keys.Set(then); err != nil {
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
	if err := keys.Set(map[string][]byte{"a": {0xff}}); err == nil {
		t.Fatal("a value that is not UTF-8 was said as set")
	}
	if err := keys.Set(map[string][]byte{string([]byte{0xff}): []byte("{}")}); err == nil {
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
// "<-- work get's picked up by Mycelia"
// 「[Fable 5.2] The two swaps the node's backlog makes (server/github_backlog_etcd.go): a key」
// 「[Fable 5.2] is put only while etcd does not hold it, so one that stands is not written」
// 「[Fable 5.2] over; and a key is taken out whatever it holds, one not there being none to take.」
func TestAKeyIsPlacedOnlyWhileAbsentAndTakenOutWhateverItHolds(t *testing.T) {
	prefix := fmt.Sprintf("/keys-go/%d_%d/", os.Getpid(), time.Now().UnixNano())
	keys, err := OpenKeys(endpoint(t), prefix)
	if err != nil {
		t.Fatalf("OpenKeys at %s: %v", prefix, err)
	}
	t.Cleanup(keys.Close)
	key := prefix + "github-job/7"

	placed, err := keys.Swap(map[string]int64{key: 0}, map[string][]byte{key: []byte(`{"name":"first"}`)}, nil)
	if err != nil || !placed {
		t.Fatalf("a key etcd does not hold was not placed: %v, %v", placed, err)
	}
	placed, err = keys.Swap(map[string]int64{key: 0}, map[string][]byte{key: []byte(`{"name":"second"}`)}, nil)
	if err != nil || placed {
		t.Fatalf("a key that stands was placed again: %v, %v", placed, err)
	}
	read, err := keys.Read(key)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got := string(read[key].Value); got != `{"name":"first"}` {
		t.Fatalf("the key holds %q, want what was placed first", got)
	}

	for _, when := range []string{"while it stands", "once it is gone"} {
		taken, err := keys.Swap(map[string]int64{}, map[string][]byte{}, []string{key})
		if err != nil || !taken {
			t.Fatalf("taken out %s: %v, %v", when, taken, err)
		}
		if read, err = keys.Read(key); err != nil || len(read) != 0 {
			t.Fatalf("after it was taken out %s the key reads %v, %v", when, read, err)
		}
	}
}
