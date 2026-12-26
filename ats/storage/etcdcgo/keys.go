//go:build cgo && rustetcd

package etcdcgo

/*
#include "etcd_ffi.h"
#include <stdlib.h>
*/
import "C"

import (
	"encoding/json"
	"sync"
	"time"
	"unicode/utf8"
	"unsafe"

	errors "github.com/teranos/sacred-error"
)

// "our gap is kv"

// "can't and etcd key's be made to evict in like an hour after it's key is set to certain value"
// "and/or also evict if it's key value hasn't been changed since like three hours?"
// "if we want to keep things longer that is an intentional act, not something the system should decide to just linger on."
// "but since when do we think it's okay to just trust callers with this?"
// "then we need to fix it on all caller"
//
// 「[Opus 5.6] Stays is how long what is put into etcd stays there. etcd has no setting for it and」
// 「[Opus 5.6] keeps what nobody gave an end, so every put here takes one: For or UntilTakenOut. One」
// 「[Opus 5.6] made any other way says nothing, and the put is refused (ffi.rs stays_of).」
type Stays struct{ said any }

// 「[Opus 5.6] For is a stay etcd itself ends, so long after the put.」
func For(long time.Duration) Stays { return Stays{int64(long / time.Second)} }

// 「[Opus 5.6] UntilTakenOut is a stay something else ends: said on purpose, where it is put.」
var UntilTakenOut = Stays{"until taken out"}

// 「[Opus 5.5] Keys are what the node holds as a map, kept in etcd key by key under
// 「[Opus 5.5] one prefix, so a reader watches the prefix and has it as the node does.」」
type Keys struct {
	ptr    unsafe.Pointer // *C.EtcdKeys
	prefix string
	mu     sync.Mutex
	closed bool
}

// 「[Opus 5.5] OpenKeys connects to the etcd at endpoint, for the keys under prefix,
// 「[Opus 5.5] which starts and ends at /.」」
func OpenKeys(endpoint, prefix string) (*Keys, error) {
	cEndpoint := C.CString(endpoint)
	defer C.free(unsafe.Pointer(cEndpoint))
	cPrefix := C.CString(prefix)
	defer C.free(unsafe.Pointer(cPrefix))

	result := C.etcd_keys_new(cEndpoint, cPrefix)
	defer C.etcd_keys_open_result_free(result)
	if !result.success {
		return nil, failed(result.error_msg, "failed to open the keys at %s under %s", endpoint, prefix)
	}
	return &Keys{ptr: unsafe.Pointer(result.keys), prefix: prefix}, nil
}

// "names and collections and just smaller things, messages say's status"
//
// OpenKeysAs is OpenKeys asking as user with password, whose role reaches only
// the keys the node keeps. An empty user asks as nobody, and so does an etcd
// that authenticates nobody yet.
func OpenKeysAs(endpoint, prefix, user, password string) (*Keys, error) {
	cEndpoint := C.CString(endpoint)
	defer C.free(unsafe.Pointer(cEndpoint))
	cPrefix := C.CString(prefix)
	defer C.free(unsafe.Pointer(cPrefix))
	cUser := C.CString(user)
	defer C.free(unsafe.Pointer(cUser))
	cPassword := C.CString(password)
	defer C.free(unsafe.Pointer(cPassword))

	result := C.etcd_keys_new_as(cEndpoint, cPrefix, cUser, cPassword)
	defer C.etcd_keys_open_result_free(result)
	if !result.success {
		return nil, failed(result.error_msg, "failed to open the keys at %s under %s as %q", endpoint, prefix, user)
	}
	return &Keys{ptr: unsafe.Pointer(result.keys), prefix: prefix}, nil
}

// 「[Opus 5.5] Close frees the Rust keys and their client. Safe to call more than once.」
func (k *Keys) Close() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		return
	}
	C.etcd_keys_free((*C.EtcdKeys)(k.ptr))
	k.closed = true
}

// 「[Opus 5.5] Set makes the prefix hold whole: what changed or is new is put, what is
// 「[Opus 5.5] not in it is deleted, and what holds the same is left.」」
func (k *Keys) Set(whole map[string][]byte, stays Stays) error {
	asText := make(map[string]string, len(whole))
	for name, value := range whole {
		// 「[Opus 5.5] JSON carries UTF-8 alone: anything else would arrive changed and be said as set.」
		if !utf8.ValidString(name) {
			return errors.Newf("a name under %s is not UTF-8 (%q), and etcd is handed it as JSON", k.prefix, name)
		}
		if !utf8.Valid(value) {
			return errors.Newf("what %s%s holds is not UTF-8, and etcd is handed it as JSON", k.prefix, name)
		}
		asText[name] = string(value)
	}
	body, err := json.Marshal(asText)
	if err != nil {
		return errors.Wrapf(err, "what %s holds did not marshal", k.prefix)
	}
	cJSON := C.CString(string(body))
	defer C.free(unsafe.Pointer(cJSON))
	said, err := json.Marshal(stays.said)
	if err != nil {
		return errors.Wrapf(err, "how long what %s holds stays did not marshal", k.prefix)
	}
	cStays := C.CString(string(said))
	defer C.free(unsafe.Pointer(cStays))

	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		return errors.Newf("the keys under %s are closed", k.prefix)
	}
	result := C.etcd_keys_set((*C.EtcdKeys)(k.ptr), cJSON, cStays)
	defer C.etcd_storage_result_free(result)
	if !result.success {
		return failed(result.error_msg, "etcd did not take what %s holds", k.prefix)
	}
	return nil
}

// 「[Opus 5.5] Held is what the prefix holds, each by its name under the prefix.」
func (k *Keys) Held() (map[string][]byte, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		return nil, errors.Newf("the keys under %s are closed", k.prefix)
	}
	result := C.etcd_keys_held((*C.EtcdKeys)(k.ptr))
	defer C.etcd_held_result_free(result)
	if !result.success {
		return nil, failed(result.error_msg, "what %s holds was not read", k.prefix)
	}
	var asText map[string]string
	if err := json.Unmarshal([]byte(C.GoString(result.json)), &asText); err != nil {
		return nil, errors.Wrapf(err, "what %s holds is not JSON", k.prefix)
	}
	held := make(map[string][]byte, len(asText))
	for name, value := range asText {
		held[name] = []byte(value)
	}
	return held, nil
}

// "LAYE OWNS IDENTITY"

// 「[Opus 5.5] Kept is what one whole key holds, and the revision it was last put at.」
type Kept struct {
	Value    []byte
	Revision int64
}

// 「[Opus 5.5] Read is what each of keys holds, each a whole key starting at /. A key
// 「[Opus 5.5] etcd does not hold is left out.」」
func (k *Keys) Read(keys ...string) (map[string]Kept, error) {
	body, err := json.Marshal(keys)
	if err != nil {
		return nil, errors.Wrap(err, "the keys to read did not marshal")
	}
	cJSON := C.CString(string(body))
	defer C.free(unsafe.Pointer(cJSON))

	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		return nil, errors.Newf("the keys under %s are closed", k.prefix)
	}
	result := C.etcd_keys_read((*C.EtcdKeys)(k.ptr), cJSON)
	defer C.etcd_held_result_free(result)
	if !result.success {
		return nil, failed(result.error_msg, "%v were not read", keys)
	}
	var read map[string]struct {
		Value    string `json:"value"`
		Revision int64  `json:"revision"`
	}
	if err := json.Unmarshal([]byte(C.GoString(result.json)), &read); err != nil {
		return nil, errors.Wrapf(err, "what %v hold is not JSON", keys)
	}
	kept := make(map[string]Kept, len(read))
	for key, held := range read {
		kept[key] = Kept{Value: []byte(held.Value), Revision: held.Revision}
	}
	return kept, nil
}

// "lease based node presence ?"
//
// 「[Opus 5.5] Present keeps name under the prefix, as value, while lease is kept alive: lease」
// 「[Opus 5.5] is renewed for another ttl seconds, and while it is not alive a new one is」
// 「[Opus 5.5] granted and name put under it. It answers the lease name is held under, to」
// 「[Opus 5.5] renew with next time. Etcd deletes name itself once nobody renews it for ttl」
// 「[Opus 5.5] seconds.」
func (k *Keys) Present(name string, value []byte, ttlSeconds, lease int64) (int64, error) {
	if !utf8.Valid(value) {
		return 0, errors.Newf("what %s%s is to hold is not UTF-8", k.prefix, name)
	}
	cName := C.CString(name)
	defer C.free(unsafe.Pointer(cName))
	cValue := C.CString(string(value))
	defer C.free(unsafe.Pointer(cValue))

	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		return 0, errors.Newf("the keys under %s are closed", k.prefix)
	}
	result := C.etcd_keys_present((*C.EtcdKeys)(k.ptr), cName, cValue, C.int64_t(ttlSeconds), C.int64_t(lease))
	defer C.etcd_held_result_free(result)
	if !result.success {
		return 0, failed(result.error_msg, "%s%s was not kept present", k.prefix, name)
	}
	var answered struct {
		Lease int64 `json:"lease"`
	}
	if err := json.Unmarshal([]byte(C.GoString(result.json)), &answered); err != nil {
		return 0, errors.Wrap(err, "etcd's answer to being present is not JSON")
	}
	return answered.Lease, nil
}

// 「[Opus 5.5] Absent ends lease now, and the key held under it goes with it.」
func (k *Keys) Absent(lease int64) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		return errors.Newf("the keys under %s are closed", k.prefix)
	}
	result := C.etcd_keys_absent((*C.EtcdKeys)(k.ptr), C.int64_t(lease))
	defer C.etcd_storage_result_free(result)
	if !result.success {
		return failed(result.error_msg, "the lease %d under %s was not ended", lease, k.prefix)
	}
	return nil
}

// 「[Opus 5.5] Swap puts put and deletes del only while each key in unchanged is at the
// 「[Opus 5.5] revision named, 0 for a key etcd does not hold; each a whole key. False when
// 「[Opus 5.5] one moved, and then nothing was written.」」
// 「[Fable 5.2] A key put again before its time is over starts over with that put.」
func (k *Keys) Swap(unchanged map[string]int64, put map[string][]byte, del []string, stays Stays) (bool, error) {
	asText := make(map[string]string, len(put))
	for key, value := range put {
		if !utf8.Valid(value) {
			return false, errors.Newf("what %s is to hold is not UTF-8, and etcd is handed it as JSON", key)
		}
		asText[key] = string(value)
	}
	body, err := json.Marshal(map[string]any{"unchanged": unchanged, "put": asText, "delete": del, "stays": stays.said})
	if err != nil {
		return false, errors.Wrap(err, "the swap did not marshal")
	}
	cJSON := C.CString(string(body))
	defer C.free(unsafe.Pointer(cJSON))

	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		return false, errors.Newf("the keys under %s are closed", k.prefix)
	}
	result := C.etcd_keys_swap((*C.EtcdKeys)(k.ptr), cJSON)
	defer C.etcd_held_result_free(result)
	if !result.success {
		return false, failed(result.error_msg, "etcd did not answer the swap")
	}
	var answered struct {
		Swapped bool `json:"swapped"`
	}
	if err := json.Unmarshal([]byte(C.GoString(result.json)), &answered); err != nil {
		return false, errors.Wrap(err, "etcd's answer to the swap is not JSON")
	}
	return answered.Swapped, nil
}
