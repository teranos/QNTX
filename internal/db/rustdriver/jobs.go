//go:build !quickdev

package rustdriver

/*
#include "storage_ffi.h"
#include <stdlib.h>
*/
import "C"

import (
	"time"
	"unsafe"

	errors "github.com/teranos/sacred-error"
)

// "The job store moves into ats-sqlite, with the payload written once and a
// small status row that gets updated."
//
// 「[Opus 5.5] pulse/async's Store finds these on the *sql.DB's driver and writes its jobs」
// 「[Opus 5.5] through crates/ats-sqlite/src/jobs.rs, under the same write lock as Exec.」

// 「[Opus 5.5] CreateJob writes one job, row being crates/ats-sqlite's JobRow as JSON.」
func (d *RustDriver) CreateJob(row []byte) error {
	_, err := d.writeJob("job_create", row, func(j *C.char) C.ExecResultC { return C.job_create(d.store, j) })
	return err
}

// 「[Opus 5.5] UpdateJob writes one job's status row, and its payload only if row holds a」
// 「[Opus 5.5] different one; it says how many jobs it updated, 0 for one that is not there.」
func (d *RustDriver) UpdateJob(row []byte) (int64, error) {
	return d.writeJob("job_update", row, func(j *C.char) C.ExecResultC { return C.job_update(d.store, j) })
}

// 「[Opus 5.5] ForgetPayloads removes the payloads of at most atMost of handler's completed」
// 「[Opus 5.5] or cancelled jobs, and says how many.」
func (d *RustDriver) ForgetPayloads(handler string, atMost int) (int64, error) {
	cHandler := C.CString(handler)
	defer C.free(unsafe.Pointer(cHandler))
	return d.locked("job_forget_payloads "+handler, func() C.ExecResultC {
		return C.job_forget_payloads(d.store, cHandler, C.int64_t(atMost))
	})
}

func (d *RustDriver) writeJob(name string, row []byte, call func(*C.char) C.ExecResultC) (int64, error) {
	cRow := C.CString(string(row))
	defer C.free(unsafe.Pointer(cRow))
	return d.locked(name, func() C.ExecResultC { return call(cRow) })
}

func (d *RustDriver) locked(name string, call func() C.ExecResultC) (int64, error) {
	asked := time.Now()
	d.muWrite.Lock()
	defer d.muWrite.Unlock()
	held := time.Now()
	if d.caller != "" {
		setCaller(d.caller)
	}
	result := call()
	timed("write", d.caller, name, asked, held, time.Now())
	defer C.exec_result_free(result)
	if !bool(result.success) {
		return 0, errors.Newf("%s failed: %s", name, C.GoString(result.error_msg))
	}
	return int64(result.rows_affected), nil
}
