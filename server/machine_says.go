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
	"os"
	"strings"
	"sync"

	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

const (
	machinePrefix = "/machine/"
	// 「[Fable 5.2] machineNamedBy is what names the machine to its mycelia, and to the node beside it.」
	machineNamedBy = "MYCELIA_NODE"
	// "I am ready for work"
	machineReady = "I am ready for work"
	// "i am overloaded"
	machineOverloaded = "i am overloaded"

	// "idle, which is no activity pretty much"
	machineIdle = "idle"
	// "calm,"
	machineCalm = "calm"
	// "I could pick up work,"
	machineCouldPickUp = "I could pick up work"
	// "I'm almost overloaded,"
	// "and a deploy of QNTX would still get through"
	machineAlmostOverloaded = "I'm almost overloaded"
)

// 「[Opus 5.5] machineSaid is what one machine says: its sentence, and why.」
type machineSaid struct {
	Says string `json:"says"`
	Why  string `json:"why"`
	// "so QNTX is given 5m at least to do things before it get's killed again."
	//
	// 「[Opus 5.6] What the machine says apart from its services being let be and what its mycelia puts」
	// 「[Opus 5.6] (Ground-Institute/mycelia running.d); empty where it is the same.」
	Itself    string `json:"itself"`
	ItselfWhy string `json:"itself_why"`
	// 「[Opus 5.5] What memory it could give without swapping, in bytes; 0 where it says none.」
	MemAvailable int64 `json:"mem_available"`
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
	switch s.Says {
	case machineReady, machineIdle, machineCalm, machineCouldPickUp:
		return ""
	}
	switch {
	case s.Says == "":
		return "nothing of itself"
	case s.Why == "":
		return s.Says
	}
	return s.Says + ": " + s.Why
}

// 「[Opus 5.5] machineName is the machine this node runs on, as its mycelia names it: the host name」
// 「[Opus 5.5] to its first dot.」
// 「[Fable 5.2] And MYCELIA_NODE where the machine is named by it, which its mycelia takes before the」
// 「[Fable 5.2] host name (Ground-Institute/mycelia running.d). T's mycelia says itself at /machine/T,」
// 「[Fable 5.2] and its host is t: by the host name alone T's node read nothing of its machine.」
func machineName() string {
	if named := strings.TrimSpace(os.Getenv(machineNamedBy)); named != "" {
		return named
	}
	name, err := os.Hostname()
	if err != nil || name == "" {
		return "node"
	}
	short, _, _ := strings.Cut(name, ".")
	return short
}

// "that decides is th runner gets to do anything at all"
// "so it should, based on Mycelia readings,"
//
// 「[Opus 5.6] forItsOwn is what the machine says to a node that has work of its own: that the node is」
// 「[Opus 5.6] let be holds the work of others, and no job of the node.」
func (s machineSaid) forItsOwn() machineSaid {
	if s.Itself != "" {
		s.Says, s.Why = s.Itself, s.ItselfWhy
	}
	return s
}

// 「[Opus 5.5] machineHoldsJobs is what Pulse asks before it takes a job. A machine that says nothing of」
// 「[Opus 5.5] itself holds no job: a node whose machine has no mycelia works as it did. What was not」
// 「[Opus 5.5] read is said once, and holds nothing either.」
func machineHoldsJobs(name string, says func(machine string) (machineSaid, error), logger *zap.SugaredLogger) func() string {
	// 「[Opus 5.6] Each worker of Pulse asks, and more than one at a time.」
	var mu sync.Mutex
	unread := ""
	changedTo := func(now string) bool {
		mu.Lock()
		defer mu.Unlock()
		changed := now != unread
		unread = now
		return changed
	}
	return func() string {
		said, err := says(name)
		if err != nil {
			if changedTo(err.Error()) {
				logger.Errorw("What the machine says was not read, so Pulse takes jobs without it", "machine", name, "error", err)
			}
			return ""
		}
		changedTo("")
		if said.Says == "" {
			return ""
		}
		if why := said.forItsOwn().holds(); why != "" {
			return name + " says " + why
		}
		return ""
	}
}
