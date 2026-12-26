package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/teranos/QNTX/plugin/grpc/services"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] saidThere is an etcd machines say themselves in, and read their limit from.」
type saidThere struct {
	said, may map[string][]byte
	refuses   error
	puts      int
}

func (k *saidThere) sent() (map[string][]byte, error)   { return k.said, nil }
func (k *saidThere) limits() (map[string][]byte, error) { return k.may, nil }
func (k *saidThere) limit(machine string, value []byte) error {
	if k.refuses != nil {
		return k.refuses
	}
	k.puts++
	k.may[machine] = value
	return nil
}

func (k *saidThere) says(machine string, at time.Time, sent, limit int64, held bool) {
	k.said[machine] = []byte(fmt.Sprintf(`{"month":%q,"sent":%d,"limit":%d,"held":%t,"at":%q,"to":[{"name":"q","sent":%d,"said":7},{"name":"rest","sent":1}]}`,
		at.UTC().Format(usageMonth), sent, limit, held, at.UTC().Format(time.RFC3339), sent-1))
}

func (k *saidThere) told(t *testing.T, machine string) machineLimit {
	var may machineLimit
	require.NoError(t, json.Unmarshal(k.may[machine], &may))
	return may
}

// 「[Opus 5.6] machinesServer is a node machines say themselves to, at now, and what it mailed ROOT.」
func machinesServer(t *testing.T, now *time.Time) (*QNTXServer, *saidThere, *[]string) {
	s := usageServer(t, newBilled(now.Format(time.DateOnly)))
	s.usage.clock = func() time.Time { return *now }
	there, mailed := &saidThere{said: map[string][]byte{}, may: map[string][]byte{}}, &[]string{}
	s.machines.keeper = there
	s.machines.mails = func(m services.NodeMail) error { *mailed = append(*mailed, m.Subject); return nil }
	return s, there, mailed
}

func pressMachine(t *testing.T, s *QNTXServer, body string) (int, usageMachinesSaid) {
	w := httptest.NewRecorder()
	s.HandleUsageMachine(w, httptest.NewRequest(http.MethodPost, usageMachinePath, bytes.NewBufferString(body)))
	var said usageMachinesSaid
	if w.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &said))
	}
	return w.Code, said
}

// "with usage alert in QNTX"
func TestROOTIsMailedOnceOfAMachineNearItsLimitHeldAtItAndSilent(t *testing.T) {
	now, ctx := aThursday, context.Background()
	s, there, mailed := machinesServer(t, &now)
	reads := func() { require.NoError(t, s.readMachines(ctx, there, now)) }

	there.says("Z", now, 79, 100, false)
	reads()
	assert.Empty(t, *mailed)
	there.says("Z", now, 80, 100, false)
	reads()
	reads()
	assert.Equal(t, []string{"Z nears its limit"}, *mailed)
	there.says("Z", now, 103, 100, true)
	reads()
	reads()
	assert.Equal(t, []string{"Z nears its limit", "Z is held at its limit"}, *mailed)

	// 「[Opus 5.6] Given more, the new limit is neared anew.」
	there.says("Z", now, 103, 110, false)
	reads()
	assert.Len(t, *mailed, 3)

	// 「[Opus 5.6] Its lease ended, and etcd holds nothing of it: what it last said still stands here.」
	delete(there.said, "Z")
	now = now.Add(machineQuiet + time.Minute)
	reads()
	reads()
	assert.Equal(t, "Z says nothing any more", (*mailed)[3])
	assert.Len(t, *mailed, 4)
	said, err := s.machinesNow(ctx, now)
	require.NoError(t, err)
	assert.True(t, said.Machines[0].Quiet)
	assert.EqualValues(t, 103, said.Machines[0].Sent)
}

func TestAMailThatDidNotGoIsTriedAgain(t *testing.T) {
	now, ctx := aThursday, context.Background()
	s, there, mailed := machinesServer(t, &now)
	goes := s.machines.mails
	s.machines.mails = func(services.NodeMail) error { return errors.New("the relay is out") }
	there.says("Z", now, 100, 100, true)
	assert.ErrorContains(t, s.readMachines(ctx, there, now), "the relay is out")
	s.machines.mails = goes
	require.NoError(t, s.readMachines(ctx, there, now))
	assert.Equal(t, []string{"Z is held at its limit"}, *mailed)
}

func TestAMachineIsToldItsLimitAndWhatItWasGivenEndsWithTheMonth(t *testing.T) {
	now, ctx := aThursday, context.Background()
	s, there, _ := machinesServer(t, &now)
	there.says("Z", now, 10, 100_000_000, false)
	require.NoError(t, s.readMachines(ctx, there, now))
	assert.Empty(t, there.may, "ROOT said no limit, and its image's stands")

	code, _ := pressMachine(t, s, `{"machine":"Z","each":200000000}`)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, machineLimit{Egress: 200_000_000, Month: "2026-12", At: "2026-12-17T12:00:00Z"}, there.told(t, "Z"))

	_, said := pressMachine(t, s, `{"machine":"Z","give":true}`)
	assert.EqualValues(t, 220_000_000, there.told(t, "Z").Egress)
	assert.EqualValues(t, 200_000_000, *said.Machines[0].Each)
	assert.EqualValues(t, 220_000_000, *said.Machines[0].Ceiling)

	puts := there.puts
	require.NoError(t, s.readMachines(ctx, there, now))
	assert.Equal(t, puts, there.puts, "a limit that stands is not put again")

	now = time.Date(2027, 1, 1, 0, 1, 0, 0, time.UTC)
	there.says("Z", now, 1, 220_000_000, false)
	require.NoError(t, s.readMachines(ctx, there, now))
	assert.Equal(t, machineLimit{Egress: 200_000_000, Month: "2027-01", At: "2027-01-01T00:01:00Z"}, there.told(t, "Z"))
}

func TestAPausedMachineMaySendNothingUntilResumed(t *testing.T) {
	now, ctx := aThursday, context.Background()
	s, there, mailed := machinesServer(t, &now)
	there.says("Z", now, 10, 100, false)
	require.NoError(t, s.readMachines(ctx, there, now))

	_, said := pressMachine(t, s, `{"machine":"Z","paused":true}`)
	assert.True(t, said.Machines[0].Paused)
	assert.Zero(t, there.told(t, "Z").Egress)
	there.says("Z", now, 10, 0, true)
	require.NoError(t, s.readMachines(ctx, there, now))
	assert.Empty(t, *mailed, "ROOT paused it, and is not mailed that it is held")

	pressMachine(t, s, `{"machine":"Z","paused":false}`)
	assert.EqualValues(t, 100, there.told(t, "Z").Egress, "the limit it held itself to before")
}

// "yeh, but how to be free for real"
func TestNoLimitGoesOverWhatIsFree(t *testing.T) {
	now, ctx := aThursday, context.Background()
	s, there, _ := machinesServer(t, &now)
	there.says("Z", now, 10, 100, false)
	require.NoError(t, s.readMachines(ctx, there, now))

	code, said := pressMachine(t, s, `{"machine":"Z","free":1000,"free_until":"2027-12-25"}`)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "2027-12-25", said.Machines[0].FreeUntil)
	assert.Nil(t, said.Machines[0].Each, "what is free is no limit")
	assert.Empty(t, there.may)

	for _, refused := range []string{
		`{"machine":"Z","each":1001}`, `{"machine":"Z","each":0}`, `{"machine":"Z","free":1000,"free_until":"soon"}`,
		`{"machine":"nobody","each":5}`, `{"machine":"Z"}`, `{"machine":"Z","each":5,"give":true}`,
	} {
		code, _ = pressMachine(t, s, refused)
		assert.Equal(t, http.StatusBadRequest, code, refused)
	}
	pressMachine(t, s, `{"machine":"Z","each":1000}`)
	code, _ = pressMachine(t, s, `{"machine":"Z","give":true}`)
	assert.Equal(t, http.StatusBadRequest, code)
	assert.EqualValues(t, 1000, there.told(t, "Z").Egress)
}

func TestALimitEtcdDidNotTakeIsSaidOnTheMachineAndPutAtTheNextReading(t *testing.T) {
	now, ctx := aThursday, context.Background()
	s, there, _ := machinesServer(t, &now)
	there.says("Z", now, 10, 100, false)
	require.NoError(t, s.readMachines(ctx, there, now))
	there.refuses = errors.New("permission denied")
	_, said := pressMachine(t, s, `{"machine":"Z","each":50}`)
	assert.Contains(t, said.Machines[0].NotDone, "permission denied")
	there.refuses = nil
	require.NoError(t, s.readMachines(ctx, there, now))
	assert.EqualValues(t, 50, there.told(t, "Z").Egress)
	said, err := s.machinesNow(ctx, now)
	require.NoError(t, err)
	assert.Empty(t, said.Machines[0].NotDone)
}

// "i still think it would be a good idea to have this cost thing be exposed in usage"
func TestAMachineShowsItsPaceAndWhereItsTrafficWent(t *testing.T) {
	now, ctx := aThursday, context.Background()
	s, there, _ := machinesServer(t, &now)
	there.says("Z", now, 100, 100_000, false)
	require.NoError(t, s.readMachines(ctx, there, now))
	said, err := s.machinesNow(ctx, now)
	require.NoError(t, err)
	assert.Nil(t, said.Machines[0].PerDay, "heard once, it has no pace")

	now = now.Add(6 * time.Hour)
	there.says("Z", now, 700, 100_000, false)
	require.NoError(t, s.readMachines(ctx, there, now))
	said, err = s.machinesNow(ctx, now)
	require.NoError(t, err)
	z := said.Machines[0]
	assert.EqualValues(t, 2400, *z.PerDay)
	assert.EqualValues(t, 700+int64(2400*14.25), *z.ByEnd, "14 days and 6 hours to the end of the month")
	assert.EqualValues(t, 600, z.Hours[usageHoursDrawn-1])
	assert.Equal(t, "q", z.To[0].Name)
	assert.EqualValues(t, 699, z.To[0].Sent)
	assert.EqualValues(t, 7, *z.To[0].Said)
	assert.Nil(t, z.To[1].Said)
}

func TestAMachineThatDoesNotReadIsSaidAndTheOthersStand(t *testing.T) {
	now, ctx := aThursday, context.Background()
	s, there, _ := machinesServer(t, &now)
	there.says("Z", now, 10, 100, false)
	there.said["G"] = []byte(`{"sent":`)
	assert.Error(t, s.readMachines(ctx, there, now))
	said, err := s.machinesNow(ctx, now)
	require.NoError(t, err)
	require.Len(t, said.Machines, 1)
	assert.Contains(t, said.Why, "G")
	assert.Contains(t, said.Why, `{"sent":`)
}
