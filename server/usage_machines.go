package server

// "yeh, but how to be free for real"
// "with usage alert in QNTX"
// "i still think it would be a good idea to have this cost thing be exposed in usage"
//
// 「[Opus 5.6] A machine at a provider that gives some traffic for free says what it sent this UTC month at」
// 「[Opus 5.6] /sent/<machine>, and holds itself to what stands at /limit/<machine> (Ground-Institute/mycelia).」
// 「[Opus 5.6] The node says the limit, shows what was sent and to where, and mails ROOT when a machine nears」
// 「[Opus 5.6] its limit, is held at it, or says nothing any more. It stops no machine itself.」

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/plugin/grpc/services"
	errors "github.com/teranos/sacred-error"
)

const (
	usageMachinePath   = "/api/usage/machine"
	machineSentPrefix  = "/sent/"
	machineLimitPrefix = "/limit/"
	usageMonth         = "2006-01"
	usageHour          = "2006-01-02T15"
	// 「[Opus 5.6] machineNears is how much of its limit a machine has sent when ROOT is mailed.」
	machineNears = 0.8
	// 「[Opus 5.6] A machine says itself every hour. machineQuiet is two of those missed.」
	machineQuiet = 2 * time.Hour
	// 「[Opus 5.6] machineSaidKept is how long what a machine said is kept: the month after it is gone too.」
	machineSaidKept = 62 * 24 * time.Hour
	// 「[Opus 5.6] machineGives is what part of its limit one press gives a machine more this month.」
	machineGives = 10
)

// 「[Opus 5.6] machineKeeper is where machines say what they sent, and read what they may send, by name.」
type machineKeeper interface {
	sent() (map[string][]byte, error)
	limits() (map[string][]byte, error)
	limit(machine string, value []byte) error
}

// 「[Opus 5.6] machineTo is what left a machine for one place. Said is what was content in it; not said, it is」
// 「[Opus 5.6] not known.」
type machineTo struct {
	Name string `json:"name"`
	Sent int64  `json:"sent"`
	Said *int64 `json:"said,omitempty"`
}

// 「[Opus 5.6] machineSent is what stands at /sent/<machine>.」
type machineSent struct {
	Month string      `json:"month"`
	Sent  int64       `json:"sent"`
	Limit int64       `json:"limit"`
	Held  bool        `json:"held"`
	At    time.Time   `json:"at"`
	To    []machineTo `json:"to"`
}

func machineSentOf(value []byte) (machineSent, error) {
	var said machineSent
	if err := json.Unmarshal(value, &said); err != nil {
		return said, errors.Wrapf(err, "what the machine says it sent is not readable JSON: %s", value)
	}
	if _, err := time.Parse(usageMonth, said.Month); err != nil || said.At.IsZero() || said.Sent < 0 {
		return said, errors.Newf("what the machine says it sent names no month, no time or no amount: %s", value)
	}
	return said, nil
}

// 「[Opus 5.6] machineLimit is what stands at /limit/<machine>: bytes for the whole of that UTC month. 0 lets」
// 「[Opus 5.6] through only the way in, and the asking for this.」
type machineLimit struct {
	Egress int64  `json:"egress"`
	Month  string `json:"month"`
	At     string `json:"at"`
}

// 「[Opus 5.6] usageMachine is one machine as the element reads it.」
type usageMachine struct {
	Machine string `json:"machine"`
	Sent    int64  `json:"sent"`
	// 「[Opus 5.6] Limit is what the machine holds itself to. Each is what ROOT said a month, Ceiling that with」
	// 「[Opus 5.6] what was given this month; neither is said where ROOT said none, and the image's limit stands.」
	Limit   int64  `json:"limit"`
	Each    *int64 `json:"each,omitempty"`
	Ceiling *int64 `json:"ceiling,omitempty"`
	Held    bool   `json:"held"`
	Paused  bool   `json:"paused"`
	// 「[Opus 5.6] Free is what the provider gives a month, and FreeUntil the day it stops.」
	Free      *int64 `json:"free,omitempty"`
	FreeUntil string `json:"free_until,omitempty"`
	// 「[Opus 5.6] PerDay is the pace of the last hours, ByEnd the month's total at it. Not said before a machine」
	// 「[Opus 5.6] was heard for an hour.」
	PerDay *int64                 `json:"per_day,omitempty"`
	ByEnd  *int64                 `json:"by_end,omitempty"`
	Hours  [usageHoursDrawn]int64 `json:"hours"`
	To     []machineTo            `json:"to"`
	ReadAt string                 `json:"read_at,omitempty"`
	Quiet  bool                   `json:"quiet"`
	// 「[Opus 5.6] NotDone is why the machine does not have the limit ROOT said, where it does not.」
	NotDone string `json:"not_done,omitempty"`
}

type usageMachinesSaid struct {
	Machines []usageMachine `json:"machines"`
	Until    string         `json:"until"`
	Why      string         `json:"why,omitempty"`
}

// 「[Opus 5.6] machineUsage is what the node holds of machines between readings.」
type machineUsage struct {
	keeper machineKeeper
	// 「[Opus 5.6] mails stands in for mailing ROOT.」
	mails func(services.NodeMail) error
	// 「[Opus 5.6] settling is held while limits are said, so a press and a reading do not cross.」
	settling sync.Mutex
	mu       sync.Mutex
	why      string
	notDone  map[string]string
}

// 「[Opus 5.6] usageMachines is whom machines say themselves to, on the one node that says their limits: the node」
// 「[Opus 5.6] that signs as the GitHub App, as for repositories. Every node reads the same etcd, and ROOT is mailed once.」
func (s *QNTXServer) usageMachines() (machineKeeper, bool) {
	if s.machines.keeper == nil {
		return nil, false
	}
	_, asks := s.usageGitHub()
	return s.machines.keeper, asks
}

func monthOf(now time.Time) (month string, ends time.Time) {
	now = now.UTC()
	return now.Format(usageMonth), time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, time.UTC)
}

// 「[Opus 5.6] keepMachines reads what machines sent as the node starts and every usageReadEvery after, until it stops.」
func (s *QNTXServer) keepMachines() {
	tick := time.NewTicker(usageReadEvery)
	defer tick.Stop()
	stood := ""
	for {
		if keeper, holds := s.usageMachines(); holds && s.ctx.Err() == nil {
			why := ""
			if err := s.readMachines(s.ctx, keeper, s.usageTime()); err != nil && s.ctx.Err() == nil {
				if why = err.Error(); why != stood {
					s.logger.Named("usage").Errorw("What machines sent was not all read, or a machine was not told its limit", "error", err)
				}
			}
			stood = why
		}
		select {
		case <-s.ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// 「[Opus 5.6] readMachines keeps what each machine says, tells each its limit, and mails ROOT what is new.」
func (s *QNTXServer) readMachines(ctx context.Context, keeper machineKeeper, now time.Time) error {
	read := s.keepWhatMachinesSay(ctx, keeper, now)
	s.machines.mu.Lock()
	s.machines.why = ""
	if read != nil {
		s.machines.why = read.Error()
	}
	s.machines.mu.Unlock()
	return everyOne(read, s.settleMachines(ctx, keeper, now), s.tellOfMachines(ctx, now))
}

func (s *QNTXServer) keepWhatMachinesSay(ctx context.Context, keeper machineKeeper, now time.Time) error {
	stands, err := keeper.sent()
	if err != nil {
		return errors.Wrap(err, "what machines sent was not read")
	}
	var failed []error
	for _, machine := range slices.Sorted(maps.Keys(stands)) {
		said, err := machineSentOf(stands[machine])
		if err != nil {
			failed = append(failed, errors.Wrap(err, machine))
			continue
		}
		if _, err := s.nodeDB.ExecContext(ctx, `INSERT INTO usage_machine_said (machine, hour, said) VALUES (?, ?, ?)
			ON CONFLICT (machine, hour) DO UPDATE SET said = excluded.said`,
			machine, said.At.UTC().Format(usageHour), string(stands[machine])); err != nil {
			failed = append(failed, errors.Wrapf(err, "what %s sent was not kept", machine))
		}
	}
	if _, err := s.nodeDB.ExecContext(ctx, `DELETE FROM usage_machine_said WHERE hour < ?`,
		now.UTC().Add(-machineSaidKept).Format(usageHour)); err != nil {
		failed = append(failed, errors.Wrap(err, "what machines said long ago was not let go"))
	}
	return everyOne(failed...)
}

// 「[Opus 5.6] settleMachines puts the limit of each machine ROOT said one for, where another or none stands: a」
// 「[Opus 5.6] press, or a month that began.」
func (s *QNTXServer) settleMachines(ctx context.Context, keeper machineKeeper, now time.Time) error {
	s.machines.settling.Lock()
	defer s.machines.settling.Unlock()
	stands, err := s.machinesNow(ctx, now)
	if err != nil {
		return err
	}
	stood, err := keeper.limits()
	if err != nil {
		err = errors.Wrap(err, "the limits machines read were not read")
	}
	month, _ := monthOf(now)
	notDone := map[string]string{}
	failed := []error{err}
	for _, one := range stands.Machines {
		if one.Ceiling == nil {
			continue
		}
		if err != nil {
			notDone[one.Machine] = err.Error()
			continue
		}
		may := machineLimit{Egress: *one.Ceiling, Month: month, At: now.UTC().Format(time.RFC3339)}
		if one.Paused {
			may.Egress = 0
		}
		var had machineLimit
		if raw, put := stood[one.Machine]; put && json.Unmarshal(raw, &had) == nil && had.Egress == may.Egress && had.Month == may.Month {
			continue
		}
		value, err := json.Marshal(may)
		if err == nil {
			err = keeper.limit(one.Machine, value)
		}
		if err != nil {
			notDone[one.Machine] = err.Error()
			failed = append(failed, err)
			continue
		}
		s.logger.Named("usage").Infow("A machine was told what it may send", "machine", one.Machine, "bytes", may.Egress, "month", month)
	}
	s.machines.mu.Lock()
	s.machines.notDone = notDone
	s.machines.mu.Unlock()
	return everyOne(failed...)
}

// 「[Opus 5.6] machinesNow is each machine that said itself or was said a limit, the nearest its limit on top.」
func (s *QNTXServer) machinesNow(ctx context.Context, now time.Time) (usageMachinesSaid, error) {
	month, ends := monthOf(now)
	said := usageMachinesSaid{Machines: []usageMachine{}, Until: ends.Format(time.RFC3339)}
	machines := map[string]*usageMachine{}
	of := func(name string) *usageMachine {
		if machines[name] == nil {
			machines[name] = &usageMachine{Machine: name, To: []machineTo{}}
		}
		return machines[name]
	}
	if err := s.machinesSaidLimits(ctx, month, of); err != nil {
		return said, err
	}
	if err := s.machinesHeard(ctx, month, now, ends, of); err != nil {
		return said, err
	}
	s.machines.mu.Lock()
	defer s.machines.mu.Unlock()
	said.Why = s.machines.why
	for name, one := range machines {
		one.NotDone = s.machines.notDone[name]
		said.Machines = append(said.Machines, *one)
	}
	// "the one running out first on top"
	part := func(one usageMachine) float64 { return float64(one.Sent) / float64(max(one.Limit, 1)) }
	slices.SortFunc(said.Machines, func(a, b usageMachine) int {
		return cmp.Or(cmp.Compare(part(b), part(a)), strings.Compare(a.Machine, b.Machine))
	})
	return said, nil
}

func (s *QNTXServer) machinesSaidLimits(ctx context.Context, month string, of func(string) *usageMachine) error {
	rows, err := s.nodeDB.QueryContext(ctx, `SELECT m.machine, m.each, m.free, m.free_until, m.paused, COALESCE(g.bytes, 0)
		FROM usage_machines m LEFT JOIN usage_machine_given g ON g.machine = m.machine AND g.month = ?`, month)
	if err != nil {
		return errors.Wrap(err, "the limits of machines were not read")
	}
	defer rows.Close()
	for rows.Next() {
		var name, until string
		var each, free sql.NullInt64
		var paused bool
		var given int64
		if err := rows.Scan(&name, &each, &free, &until, &paused, &given); err != nil {
			return errors.Wrap(err, "the limit of a machine did not read")
		}
		one := of(name)
		one.Paused, one.FreeUntil = paused, until
		if free.Valid {
			one.Free = &free.Int64
		}
		if each.Valid {
			ceiling := each.Int64 + given
			one.Each, one.Ceiling = &each.Int64, &ceiling
		}
	}
	return errors.Wrap(rows.Err(), "not every limit of a machine was read")
}

// 「[Opus 5.6] machinesHeard is what each machine last said, and what each of the last hours added.」
func (s *QNTXServer) machinesHeard(ctx context.Context, month string, now, ends time.Time, of func(string) *usageMachine) error {
	rows, err := s.nodeDB.QueryContext(ctx, `SELECT machine, said FROM usage_machine_said k
		WHERE hour >= ? OR hour = (SELECT MAX(hour) FROM usage_machine_said l WHERE l.machine = k.machine)
		ORDER BY machine, hour`, now.UTC().Add(-usageHoursDrawn*time.Hour).Format(usageHour))
	if err != nil {
		return errors.Wrap(err, "what machines sent was not read")
	}
	defer rows.Close()
	type heard struct {
		first, last machineSent
		rose        int64
	}
	all := map[string]*heard{}
	for rows.Next() {
		var name, raw string
		if err := rows.Scan(&name, &raw); err != nil {
			return errors.Wrap(err, "what a machine sent did not read")
		}
		said, err := machineSentOf([]byte(raw))
		if err != nil {
			return errors.Wrap(err, name)
		}
		had := all[name]
		if had == nil {
			all[name] = &heard{first: said, last: said}
			continue
		}
		// 「[Opus 5.6] A total that is less than before, or of another month, is counted from nothing.」
		rose := said.Sent
		if said.Month == had.last.Month && said.Sent >= had.last.Sent {
			rose -= had.last.Sent
		}
		had.rose += rose
		if hour := hourOf(said.At, now); hour >= 0 {
			of(name).Hours[hour] += rose
		}
		had.last = said
	}
	if err := rows.Err(); err != nil {
		return errors.Wrap(err, "not everything machines sent was read")
	}
	for name, had := range all {
		one, last := of(name), had.last
		one.Limit, one.Held = last.Limit, last.Held
		one.ReadAt, one.Quiet = last.At.UTC().Format(time.RFC3339), now.Sub(last.At) > machineQuiet
		if last.Month == month {
			one.Sent = last.Sent
			if last.To != nil {
				one.To = last.To
			}
		}
		if over := last.At.Sub(had.first.At); over >= time.Hour {
			perDay := int64(float64(had.rose) / over.Hours() * 24)
			byEnd := one.Sent + int64(float64(perDay)*ends.Sub(now).Hours()/24)
			one.PerDay, one.ByEnd = &perDay, &byEnd
		}
	}
	return nil
}

// 「[Opus 5.6] everyOne is all that failed, each said whole; nil where nothing did.」
func everyOne(failed ...error) error {
	failed = slices.DeleteFunc(failed, func(one error) bool { return one == nil })
	if len(failed) < 2 {
		return cmp.Or(append(failed, nil)...)
	}
	said := []string{}
	for _, one := range failed {
		said = append(said, one.Error())
	}
	return errors.New(strings.Join(said, "; "))
}

// 「[Opus 5.6] bytesSaid is an amount as a person reads it, in the thousands providers bill in.」
func bytesSaid(n int64) string {
	switch {
	case n >= 1e9:
		return fmt.Sprintf("%.2f GB", float64(n)/1e9)
	case n >= 1e6:
		return fmt.Sprintf("%.1f MB", float64(n)/1e6)
	}
	return fmt.Sprintf("%.1f kB", float64(n)/1e3)
}

// 「[Opus 5.6] tellOfMachines mails ROOT, once each: a machine near its limit, one held at it, and one that says」
// 「[Opus 5.6] nothing any more. A limit that was raised is neared and reached anew. A mail that did not go is」
// 「[Opus 5.6] tried again at the next reading.」
func (s *QNTXServer) tellOfMachines(ctx context.Context, now time.Time) error {
	said, err := s.machinesNow(ctx, now)
	if err != nil {
		return err
	}
	month, _ := monthOf(now)
	var failed []error
	for _, one := range said.Machines {
		var what, subject, body string
		sent := fmt.Sprintf("%s sent %s of %s in %s", one.Machine, bytesSaid(one.Sent), bytesSaid(one.Limit), month)
		switch {
		case one.ReadAt == "":
			continue
		case one.Quiet:
			what = "quiet since " + one.ReadAt
			subject = one.Machine + " says nothing any more"
			body = fmt.Sprintf("%s says every hour what it sent, and last said so at %s. By then it had sent %s this month.", one.Machine, one.ReadAt, bytesSaid(one.Sent))
		case one.Paused:
			continue
		case one.Held:
			what = fmt.Sprintf("held at %d in %s", one.Limit, month)
			subject = one.Machine + " is held at its limit"
			body = sent + ". It sends nothing more than the way in until it is given more in Usage, or the next month begins, UTC."
		case one.Limit > 0 && float64(one.Sent) >= machineNears*float64(one.Limit):
			what = fmt.Sprintf("near %d in %s", one.Limit, month)
			subject = one.Machine + " nears its limit"
			body = sent + "."
			if one.ByEnd != nil {
				body += fmt.Sprintf(" At the pace of the last hours it is %s by the end of the month.", bytesSaid(*one.ByEnd))
			}
		default:
			continue
		}
		for _, to := range one.To {
			body += fmt.Sprintf("\n%s: %s", to.Name, bytesSaid(to.Sent))
		}
		if err := s.tellOnce(ctx, one.Machine, what, now, services.DrawnNodeMail("usage-machine", subject, body)); err != nil {
			failed = append(failed, err)
		}
	}
	return everyOne(failed...)
}

func (s *QNTXServer) tellOnce(ctx context.Context, machine, what string, now time.Time, m services.NodeMail) error {
	var told int
	if err := s.nodeDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_machine_told WHERE machine = ? AND what = ?`, machine, what).Scan(&told); err != nil {
		return errors.Wrapf(err, "whether ROOT was mailed that %s is %s was not read", machine, what)
	}
	if told > 0 {
		return nil
	}
	mails := s.machines.mails
	if mails == nil {
		mails = func(m services.NodeMail) error { return s.mailRootNow(ctx, m) }
	}
	if err := mails(m); err != nil {
		return errors.Wrapf(err, "ROOT was not mailed that %s is %s", machine, what)
	}
	_, err := s.nodeDB.ExecContext(ctx, `INSERT INTO usage_machine_told (machine, what, at) VALUES (?, ?, ?)`, machine, what, now.UTC().Format(time.RFC3339))
	return errors.Wrapf(err, "that ROOT was mailed that %s is %s was not kept", machine, what)
}

// 「[Opus 5.6] mailRootNow mails ROOT and says whether it went.」
func (s *QNTXServer) mailRootNow(ctx context.Context, m services.NodeMail) error {
	root, found, err := s.authHandler.RootUser()
	if err != nil {
		return err
	}
	if !found {
		return errors.New("there is no ROOT User")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	_, _, err = s.nodeMailer.SendAsNode(ctx, root.ID, m)
	return err
}

// 「[Opus 5.6] machinePress is one press on a machine, in bytes.」
type machinePress struct {
	Machine string  `json:"machine"`
	Give    bool    `json:"give"`
	Paused  *bool   `json:"paused"`
	Each    *int64  `json:"each"`
	Free    *int64  `json:"free"`
	Until   *string `json:"free_until"`
}

// 「[Opus 5.6] HandleUsageMachine is the presses of a machine: POST {"machine": "Z", "each": 100000000} is what it may」
// 「[Opus 5.6] send a month from now on, {"give": true} a tenth of that more this month, {"paused": true} lets it send」
// 「[Opus 5.6] nothing until resumed, {"free": 100000000000, "free_until": "2027-12-25"} is what its provider gives,」
// 「[Opus 5.6] which no limit goes over. No line names this path, so ROOT alone reaches it.」
func (s *QNTXServer) HandleUsageMachine(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var asked machinePress
	err := json.NewDecoder(r.Body).Decode(&asked)
	says := 0
	for _, one := range []bool{asked.Give, asked.Paused != nil, asked.Each != nil, asked.Free != nil} {
		if one {
			says++
		}
	}
	if err != nil || says != 1 || (asked.Until != nil && asked.Free == nil) {
		s.usageRefused(w, governance.Say("a-press-on-a-machine-says-one"), err)
		return
	}
	keeper, holds := s.usageMachines()
	if !holds {
		s.usageRefused(w, governance.Say("this-node-says-no-machines-limit"), governance.Say("press-it-on-the-node-that-does"))
		return
	}
	// 「[Opus 5.6] A press that reached the node is carried through, waited for or not.」
	ctx, now := context.WithoutCancel(r.Context()), s.usageTime()
	refused, err := s.keepMachinePress(ctx, asked, now)
	if err != nil {
		writeWrappedError(w, s.logger, err, governance.Say("the-press-on-was-not-kept", "machine", asked.Machine), http.StatusInternalServerError)
		return
	}
	if refused != "" {
		s.usageRefused(w, refused, asked.Machine)
		return
	}
	s.logger.Named("usage").Infow("A machine was pressed", "machine", asked.Machine, "give", asked.Give, "paused", asked.Paused, "each", asked.Each, "free", asked.Free)
	if err := s.settleMachines(ctx, keeper, now); err != nil {
		s.logger.Named("usage").Errorw("A machine was not told its limit after a press", "machine", asked.Machine, "error", err)
	}
	said, err := s.machinesNow(ctx, now)
	if err != nil {
		writeWrappedError(w, s.logger, err, governance.Say("the-press-was-kept-and-what-stands"), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, said)
}

// 「[Opus 5.6] keepMachinePress writes a press on a machine down, or says why it is refused.」
func (s *QNTXServer) keepMachinePress(ctx context.Context, asked machinePress, now time.Time) (refused string, err error) {
	s.machines.settling.Lock()
	defer s.machines.settling.Unlock()
	stands, err := s.machinesNow(ctx, now)
	if err != nil {
		return "", err
	}
	at := slices.IndexFunc(stands.Machines, func(one usageMachine) bool { return one.Machine == asked.Machine })
	if at < 0 {
		return governance.Say("no-machine-says-itself-so"), nil
	}
	one, month := stands.Machines[at], ""
	month, _ = monthOf(now)
	// 「[Opus 5.6] Paused or given more before ROOT said a limit, the one the machine holds itself to becomes it.」
	each := one.Limit
	if one.Each != nil {
		each = *one.Each
	}
	given := int64(0)
	if one.Ceiling != nil {
		given = *one.Ceiling - *one.Each
	}
	free, until, paused := one.Free, one.FreeUntil, one.Paused
	switch {
	case asked.Give:
		given += each / machineGives
		paused = false
	case asked.Paused != nil:
		paused = *asked.Paused
	case asked.Each != nil:
		each = *asked.Each
	default:
		free = asked.Free
		if asked.Until != nil {
			until = *asked.Until
			if _, err := time.Parse(time.DateOnly, until); err != nil {
				return governance.Say("a-day-is-said-as-year-month-day"), nil
			}
		}
	}
	switch {
	case free != nil && *free < 1, asked.Free == nil && each < 1:
		return governance.Say("a-machines-limit-is-more-than-nothing"), nil
	case free != nil && each+given > *free:
		return governance.Say("that-is-more-than-is-free", "free", bytesSaid(*free)), nil
	}
	limit := sql.NullInt64{Int64: each, Valid: asked.Free == nil || one.Each != nil}
	tx, err := s.nodeDB.BeginTx(ctx, nil)
	if err != nil {
		return "", errors.Wrap(err, "the node's store took no press")
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO usage_machines (machine, each, free, free_until, paused, at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (machine) DO UPDATE SET each = excluded.each, free = excluded.free, free_until = excluded.free_until,
			paused = excluded.paused, at = excluded.at`, asked.Machine, limit, free, until, paused, now.UTC().Format(time.RFC3339)); err != nil {
		return "", errors.Wrapf(err, "what was said of %s was not kept", asked.Machine)
	}
	if asked.Give {
		if _, err := tx.ExecContext(ctx, `INSERT INTO usage_machine_given (machine, month, bytes) VALUES (?, ?, ?)
			ON CONFLICT (machine, month) DO UPDATE SET bytes = excluded.bytes`, asked.Machine, month, given); err != nil {
			return "", errors.Wrapf(err, "what was given %s was not kept", asked.Machine)
		}
	}
	return "", errors.Wrapf(tx.Commit(), "what was said of %s was not kept", asked.Machine)
}
