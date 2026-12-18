package server

// "why cant there be a simple"
// "I am ready for work"
// "i am working"
// "i am not ready for work"
//
// 「[Opus 5.5] What a machine says of itself stands in etcd at /machine/<machine>, put there by」
// 「[Opus 5.5] its mycelia (Ground-Institute/mycelia ready.d, running.d). The node reads the」
// 「[Opus 5.5] sentence, and works nothing out from the numbers itself.」

import (
	"encoding/json"

	errors "github.com/teranos/sacred-error"
)

const (
	machinePrefix = "/machine/"
	// "I am ready for work"
	machineReady = "I am ready for work"
)

// 「[Opus 5.5] machineSaid is what one machine says: its sentence, and why.」
type machineSaid struct {
	Says string `json:"says"`
	Why  string `json:"why"`
}

// 「[Opus 5.5] machineSaidOf is what stands at a machine's key. Its mycelia puts the key under a」
// 「[Opus 5.5] lease it keeps, so a machine that is gone says nothing: no value.」
func machineSaidOf(value []byte) (machineSaid, error) {
	if len(value) == 0 {
		return machineSaid{}, nil
	}
	var said machineSaid
	if err := json.Unmarshal(value, &said); err != nil {
		return machineSaid{}, errors.Wrapf(err, "what the machine says is not readable JSON: %s", value)
	}
	return said, nil
}

// 「[Opus 5.5] holds is why the machine is given no work, in its own words; empty where it is ready.」
func (s machineSaid) holds() string {
	switch {
	case s.Says == machineReady:
		return ""
	case s.Says == "":
		return "nothing of itself"
	case s.Why == "":
		return s.Says
	}
	return s.Says + ": " + s.Why
}
