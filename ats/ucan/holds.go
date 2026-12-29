package ucan

import (
	"slices"

	"github.com/ipfs/go-cid"
	"github.com/ucan-wg/go-ucan/token/delegation"
	"github.com/ucan-wg/go-ucan/token/invocation"

	errors "github.com/teranos/sacred-error"
)

var (
	// 「[Opus 5.6] ErrNoChain is a line whose by was not given what it gives.」
	ErrNoChain = errors.New("no chain of lines begins with whom it is of")
	// 「[Opus 5.6] ErrRevoked is a line taken back, itself or one it rests on.」
	ErrRevoked = errors.New("it was taken back")
	// 「[Opus 5.6] ErrNotTheirs is a line that takes back what its by did not give.」
	ErrNotTheirs = errors.New("it is not theirs to take back")
	// 「[Opus 5.6] ErrNothingToTake is a line that takes back one that is not kept.」
	ErrNothingToTake = errors.New("the line it takes back is not here")
	// 「[Opus 5.6] ErrNotNow is a line past its end or before its beginning, itself or one it rests on.」
	ErrNotNow = errors.New("it does not hold at this time")
	// 「[Opus 5.6] ErrTooMany is a line that rests on more lines than are looked through.」
	ErrTooMany = errors.New("it rests on more lines than are looked through")
)

const (
	// 「[Opus 5.6] Those who were given something can give it to each other in circles, so the search has an end.」
	longestChain = 16
	mostLooked   = 4096
)

// 「[Opus 5.6] Kept is every line kept, to ask which of them hold.」
type Kept struct {
	given []Line
	// 「[Opus 5.6] to is the lines that gave somebody something, by who was given it.」
	to  map[string][]Line
	ids map[string]bool
	// 「[Opus 5.6] revokedBy is who took a delegation back, by its CID.」
	revokedBy map[string][]string
}

// 「[Opus 5.6] Keep is lines to ask of.」
func Keep(lines []Line) Kept {
	kept := Kept{ids: map[string]bool{}, revokedBy: map[string][]string{}}
	for _, line := range lines {
		kept.ids[line.ID] = true
		if line.TakesBack() {
			kept.revokedBy[line.Is] = append(kept.revokedBy[line.Is], line.By)
			continue
		}
		kept.given = append(kept.given, line)
	}
	return kept
}

// 「[Opus 5.6] Has says whether the line of that CID is kept.」
func (k Kept) Has(id string) bool { return k.ids[id] }

// 「[Opus 5.6] Holds is nil when the line holds now: its by was given what it gives, by one who was, back to whom it is of.」
//
// 「[Opus 5.6] The first by gives only of itself. It is asked again each time, so an end or a revocation that comes」
// 「[Opus 5.6] later counts by itself.」
func (k Kept) Holds(line Line) error {
	if line.TakesBack() {
		return k.takes(line)
	}
	if !line.given.IsValidNow() {
		return errors.Wrapf(ErrNotNow, "%s", line.ID)
	}
	return k.from(line.Of).back(line)
}

// 「[Opus 5.6] takes is nil when a line that takes one back does: by who gave that one, or one it rests on. Kept」
// 「[Opus 5.6] before the line it names, it says nothing yet, and counts once that one is there.」
func (k Kept) takes(back Line) error {
	at := slices.IndexFunc(k.given, func(line Line) bool { return line.ID == back.Is })
	if at < 0 {
		return errors.Wrapf(ErrNothingToTake, "%s", back.Is)
	}
	named := k.given[at]
	above, seen := []Line{named}, map[string]bool{named.ID: true}
	led := k.from(named.Of)
	for len(above) > 0 {
		line := above[0]
		above = above[1:]
		if line.By == back.By {
			return nil
		}
		for _, next := range led.to[line.By] {
			if !seen[next.ID] && next.given.Command().Covers(line.given.Command()) {
				seen[next.ID] = true
				above = append(above, next)
			}
		}
	}
	return errors.Wrapf(ErrNotTheirs, "%s, by %s", back.Is, back.By)
}

// 「[Opus 5.6] from is what is kept of one, and leads back to them.」
//
// 「[Opus 5.6] Anyone let in can bring lines by keys nobody gave anything. Those lead nowhere, and are not looked」
// 「[Opus 5.6] through: a line that holds is found however many of them there are.」
func (k Kept) from(of string) Kept {
	by := map[string][]Line{}
	for _, line := range k.given {
		if line.Of == of {
			by[line.By] = append(by[line.By], line)
		}
	}
	found := Kept{revokedBy: k.revokedBy, to: map[string][]Line{}}
	led, next := map[string]bool{of: true}, []string{of}
	for len(next) > 0 {
		who := next[0]
		next = next[1:]
		for _, line := range by[who] {
			found.given = append(found.given, line)
			found.to[line.Is] = append(found.to[line.Is], line)
			if !led[line.Is] {
				led[line.Is] = true
				next = append(next, line.Is)
			}
		}
	}
	return found
}

// 「[Opus 5.6] back looks for a chain from asked to whom it is of, the shortest first, so a long way round never」
// 「[Opus 5.6] hides a short one that holds. Nil is one that does, and otherwise why the last one that said more」
// 「[Opus 5.6] than that nobody gave it did not.」
func (k Kept) back(asked Line) error {
	var why error
	because := func(err error) {
		if why == nil || errors.Is(why, ErrNoChain) || !errors.Is(err, ErrNoChain) {
			why = err
		}
	}
	looked := 0
	for paths := [][]Line{{asked}}; len(paths) > 0; paths = paths[1:] {
		path := paths[0]
		last := path[len(path)-1]
		if last.By == last.Of {
			err := k.asked(path)
			if err == nil {
				return nil
			}
			because(err)
			continue
		}
		given := false
		for _, next := range k.to[last.By] {
			if !next.given.Command().Covers(last.given.Command()) ||
				slices.ContainsFunc(path, func(on Line) bool { return on.ID == next.ID }) {
				continue
			}
			given = true
			if looked++; looked > mostLooked {
				return errors.Wrapf(ErrTooMany, "%s", asked.ID)
			}
			switch {
			case !next.given.IsValidNow():
				because(errors.Wrapf(ErrNotNow, "%s", next.ID))
			case len(path) == longestChain:
				because(errors.Wrapf(ErrTooMany, "%s", asked.ID))
			default:
				paths = append(paths, append(slices.Clone(path), next))
			}
		}
		if !given {
			because(errors.Wrapf(ErrNoChain, "%s was not given %s of %s", last.By, last.What, last.Of))
		}
	}
	return why
}

// 「[Opus 5.6] asked is what go-ucan says of a whole chain, once none of it was taken back by one who may: who gave that」
// 「[Opus 5.6] line, or one it rests on.」
func (k Kept) asked(chain []Line) error {
	proofs := make([]cid.Cid, len(chain))
	for i, line := range chain {
		proofs[i] = line.cid
		for _, who := range k.revokedBy[line.ID] {
			if slices.ContainsFunc(chain[i:], func(on Line) bool { return on.By == who }) {
				return errors.Wrapf(ErrRevoked, "%s, by %s", line.ID, who)
			}
		}
	}
	given := chain[0].given
	asks, err := invocation.New(given.Audience(), given.Command(), given.Subject(), proofs)
	if err != nil {
		return errors.Wrapf(err, "%s was not asked of go-ucan", chain[0].ID)
	}
	if err := asks.ExecutionAllowed(loaded(chain)); err != nil {
		return errors.WithSecondaryError(errors.Wrapf(ErrNoChain, "%s: %v", chain[0].ID, err), err)
	}
	return nil
}

// 「[Opus 5.6] loaded is a chain as go-ucan reads one.」
type loaded []Line

func (l loaded) GetDelegation(id cid.Cid) (*delegation.Token, error) {
	for _, line := range l {
		if line.cid.Equals(id) {
			return line.given, nil
		}
	}
	return nil, delegation.ErrDelegationNotFound
}
