package usage

import (
	"cmp"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 「[Opus 5.6] standing is what garden-123456's machines are as the test goes on: two that go, and one a person stopped.」
var standing struct {
	sync.Mutex
	machines []netMachine
	refuses  bool
}

func machinesNow() string {
	standing.Lock()
	defer standing.Unlock()
	var said []string
	for _, one := range standing.machines {
		is := one.Name + " " + one.Status
		if one.stoppedHere() {
			is += " here"
		}
		said = append(said, is)
	}
	return strings.Join(said, ", ")
}

// 「[Opus 5.6] computeStandingIn has machines as Google Compute Engine does: what is asked has begun at the next look, and is done at the one after.」
func computeStandingIn(t *testing.T) http.Handler {
	t.Helper()
	standing.Lock()
	defer standing.Unlock()
	standing.refuses, standing.machines = false, []netMachine{
		{Name: "g", Zone: "https://compute/zones/us-east1-b", Status: "RUNNING", Labels: map[string]string{"of": "pond"}},
		{Name: "h", Zone: "https://compute/zones/us-east1-c", Status: "RUNNING"},
		{Name: "shed", Zone: "https://compute/zones/us-east1-c", Status: "TERMINATED"},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		standing.Lock()
		defer standing.Unlock()
		of := strings.TrimPrefix(r.URL.Path, "/compute/v1/projects/garden-123456/")
		if of == "aggregated/instances" {
			zone, next := "us-east1-b", "more"
			if r.URL.Query().Get("pageToken") == "more" {
				zone, next = "us-east1-c", ""
			}
			var there []netMachine
			for _, one := range standing.machines {
				if strings.HasSuffix(one.Zone, zone) {
					there = append(there, one)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": map[string]any{"zones/" + zone: map[string]any{"instances": there}}, "nextPageToken": next})
			for i := range standing.machines {
				if one := &standing.machines[i]; strings.HasSuffix(one.Zone, zone) {
					one.Status = cmp.Or(map[string]string{"STOPPING": "TERMINATED", "STAGING": "RUNNING"}[one.Status], one.Status)
				}
			}
			return
		}
		if standing.refuses {
			http.Error(w, "Required 'compute.instances.stop' permission", http.StatusForbidden)
			return
		}
		for i := range standing.machines {
			one := &standing.machines[i]
			at := "zones/" + one.Zone[strings.LastIndex(one.Zone, "/")+1:] + "/instances/" + one.Name + "/"
			switch of {
			case at + "stop":
				one.Status = "STOPPING"
			case at + "start":
				one.Status = "STAGING"
			case at + "setLabels":
				var said struct {
					Labels map[string]string `json:"labels"`
				}
				if err := json.NewDecoder(r.Body).Decode(&said); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				one.Labels = said.Labels
			}
		}
		_, _ = w.Write([]byte(`{"kind":"compute#operation"}`))
	})
}

// "the limit needs to be on the project, settable via usage"
func TestAProjectThatSentItsDayIsClosedAtGoogleAndOpensWhenRaised(t *testing.T) {
	netStandingIn(t, map[string]map[string]int64{netOut: {"2026-12-26T11:59:00Z": 40_000_000}})
	s, now, mails := aNet(t)
	garden := []string{"garden-123456"}
	s.readNet(t.Context(), garden, now)

	require.Equal(t, "g TERMINATED here, h TERMINATED here, shed TERMINATED", machinesNow())
	net, _, err := s.netNow(t.Context(), garden[0], now)
	require.NoError(t, err)
	assert.True(t, net.Out.Closed)
	require.Len(t, *mails, 1)
	assert.Contains(t, (*mails)[0], "Its machines are stopped")

	code, said := pressNet(s, `{"project":"garden-123456","more":true}`)
	require.Equal(t, http.StatusOK, code, said)
	require.NoError(t, json.Unmarshal([]byte(said), &net))
	assert.False(t, net.Out.Closed)
	assert.Equal(t, "g RUNNING, h RUNNING, shed TERMINATED", machinesNow(), "raised, they go, and the one a person stopped does not")
	standing.Lock()
	assert.Equal(t, map[string]string{"of": "pond"}, standing.machines[0].Labels, "a person's own label stays")
	standing.Unlock()

	code, said = pressNet(s, `{"project":"garden-123456","per_day":1000000}`)
	require.Equal(t, http.StatusOK, code, said)
	assert.Equal(t, "g TERMINATED here, h TERMINATED here, shed TERMINATED", machinesNow(), "said lower than what went out, it closes at the press")
	s.readNet(t.Context(), garden, now.Add(24*time.Hour))
	assert.Equal(t, "g RUNNING, h RUNNING, shed TERMINATED", machinesNow(), "another day, they go")
}

// 「[Opus 5.6] A limit that did not close says so in the mail, in Usage and at the press.」
func TestAProjectGoogleDoesNotCloseIsSaidNotToBeStopped(t *testing.T) {
	netStandingIn(t, map[string]map[string]int64{netOut: {"2026-12-26T11:59:00Z": 40_000_000}})
	standing.Lock()
	standing.refuses = true
	standing.Unlock()
	s, now, mails := aNet(t)
	s.readNet(t.Context(), []string{"garden-123456"}, now)
	net, _, err := s.netNow(t.Context(), "garden-123456", now)
	require.NoError(t, err)
	assert.False(t, net.Out.Closed)
	assert.Contains(t, net.Why, "compute.instances.stop")
	require.Len(t, *mails, 1)
	assert.Contains(t, (*mails)[0], "It is NOT stopped")

	code, said := pressNet(s, `{"project":"garden-123456","per_day":2000000}`)
	assert.Equal(t, http.StatusBadGateway, code, said)
}

// 「[Opus 5.6] A node that began again and could not read Google starts nothing, also not at a press.」
func TestAProjectThatIsNotReadIsLeftAsItIs(t *testing.T) {
	netStandingIn(t, map[string]map[string]int64{netOut: {"2026-12-26T11:59:00Z": 40_000_000}})
	s, now, _ := aNet(t)
	garden := []string{"garden-123456"}
	s.readNet(t.Context(), garden, now)
	const stopped = "g TERMINATED here, h TERMINATED here, shed TERMINATED"
	require.Equal(t, stopped, machinesNow())

	s.net = map[string]netRead{}
	at := googleMonitoring
	googleMonitoring = "http://127.0.0.1:1"
	defer func() { googleMonitoring = at }()
	s.readNet(t.Context(), garden, now)
	code, said := pressNet(s, `{"project":"garden-123456","per_day":2000000}`)
	assert.Equal(t, http.StatusBadGateway, code, said)
	assert.Equal(t, stopped, machinesNow())
}
