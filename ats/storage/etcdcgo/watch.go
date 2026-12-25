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
	"unsafe"

	errors "github.com/teranos/sacred-error"
)

// "regardless of policy, we are being terribly inefficient"

// 「[Opus 5.6] Watch is one key that etcd says the changes of, so what it holds is known without asking.」
type Watch struct {
	ptr    unsafe.Pointer // *C.EtcdWatch
	key    string
	mu     sync.Mutex
	closed bool
}

// 「[Opus 5.6] WatchAs watches key, a whole key starting at /, in the etcd at endpoint, as user with」
// 「[Opus 5.6] password. An empty user asks as nobody, as OpenKeysAs has it.」
func WatchAs(endpoint, key, user, password string) (*Watch, error) {
	cEndpoint := C.CString(endpoint)
	defer C.free(unsafe.Pointer(cEndpoint))
	cKey := C.CString(key)
	defer C.free(unsafe.Pointer(cKey))
	cUser := C.CString(user)
	defer C.free(unsafe.Pointer(cUser))
	cPassword := C.CString(password)
	defer C.free(unsafe.Pointer(cPassword))

	result := C.etcd_watch_new_as(cEndpoint, cKey, cUser, cPassword)
	defer C.etcd_watch_open_result_free(result)
	if !result.success {
		return nil, failed(result.error_msg, "%s at %s is not watched as %q", key, endpoint, user)
	}
	return &Watch{ptr: unsafe.Pointer(result.watch), key: key}, nil
}

// 「[Opus 5.6] Now is what the key holds, as etcd said it last; no value and revision 0 while etcd does」
// 「[Opus 5.6] not hold it. An error is the end of the watch, until the key is watched Again.」
func (w *Watch) Now() (Kept, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return Kept{}, errors.Newf("the watch of %s is closed", w.key)
	}
	result := C.etcd_watch_now((*C.EtcdWatch)(w.ptr))
	defer C.etcd_held_result_free(result)
	if !result.success {
		return Kept{}, failed(result.error_msg, "%s is not watched any more", w.key)
	}
	var held struct {
		Value    string `json:"value"`
		Revision int64  `json:"revision"`
	}
	if err := json.Unmarshal([]byte(C.GoString(result.json)), &held); err != nil {
		return Kept{}, errors.Wrapf(err, "what %s holds is not JSON", w.key)
	}
	return Kept{Value: []byte(held.Value), Revision: held.Revision}, nil
}

// 「[Opus 5.6] Again reads the key and watches it once more, after its watch ended.」
func (w *Watch) Again() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return errors.Newf("the watch of %s is closed", w.key)
	}
	result := C.etcd_watch_again((*C.EtcdWatch)(w.ptr))
	defer C.etcd_storage_result_free(result)
	if !result.success {
		return failed(result.error_msg, "%s is not watched again", w.key)
	}
	return nil
}

// 「[Opus 5.6] Missed is why tries failed before the key was watched, handed over once; nil where none did.」
func (w *Watch) Missed() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	result := C.etcd_watch_missed((*C.EtcdWatch)(w.ptr))
	defer C.etcd_storage_result_free(result)
	if !result.success {
		return failed(result.error_msg, "%s was not watched at the first try", w.key)
	}
	return nil
}

// 「[Opus 5.6] Close ends the watch and its connection. Safe to call more than once.」
func (w *Watch) Close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	C.etcd_watch_free((*C.EtcdWatch)(w.ptr))
	w.closed = true
}
