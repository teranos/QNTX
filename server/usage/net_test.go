package usage

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] netStandingIn answers as Google does for garden-123456: minutes ending at, by way, each of the machine 1,」
// 「[Opus 5.6] or of the one named after a slash. 1 is in network g, 2 in dgn, and nothing is in shed.」
func netStandingIn(t *testing.T, said map[string]map[string]int64) *[]*http.Request {
	t.Helper()
	asked := &[]*http.Request{}
	served := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*asked = append(*asked, r)
		switch {
		case !strings.Contains(r.URL.Path, "garden-123456"):
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("Permission monitoring.timeSeries.list denied"))
			return
		case strings.HasSuffix(r.URL.Path, "/global/networks"):
			_, _ = w.Write([]byte(`{"items":[{"name":"shed"},{"name":"g"},{"name":"dgn"}]}`))
			return
		case strings.HasSuffix(r.URL.Path, "/aggregated/instances"):
			_, _ = w.Write([]byte(`{"items":{"zones/a":{"instances":[{"id":"1","networkInterfaces":[{"network":"https://x/global/networks/g"}]}]},
				"zones/b":{"instances":[{"id":"2","networkInterfaces":[{"network":"https://x/global/networks/dgn"}]}]},"zones/c":{}}}`))
			return
		}
		for way, minutes := range said {
			if !strings.Contains(r.URL.Query().Get("filter"), "/"+way+"_bytes_count") {
				continue
			}
			var series []string
			for at, bytes := range minutes {
				at, machine, named := strings.Cut(at, "/")
				if !named {
					machine = "1"
				}
				series = append(series, fmt.Sprintf(`{"resource":{"labels":{"instance_id":%q}},"points":[{"interval":{"endTime":%q},"value":{"int64Value":"%d"}}]}`, machine, at, bytes))
			}
			_, _ = fmt.Fprintf(w, `{"timeSeries":[%s]}`, strings.Join(series, ","))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	monitoring, compute := googleMonitoring, googleCompute
	googleMonitoring, googleCompute = served.URL, served.URL
	t.Cleanup(func() { served.Close(); googleMonitoring, googleCompute = monitoring, compute })
	return asked
}

func networkOf(t *testing.T, net Net, name string) NetNetwork {
	t.Helper()
	for _, one := range net.Networks {
		if one.Name == name {
			return one
		}
	}
	require.Fail(t, "no network "+name)
	return NetNetwork{}
}

// "on net out, on the fanout, you would see the different networds so you know immediatly which one is expending"
func TestNetOutIsSaidByNetwork(t *testing.T) {
	netStandingIn(t, map[string]map[string]int64{netOut: {"2026-12-26T11:59:00Z": 4_000_000, "2026-12-26T11:58:00Z/2": 1_000_000}})
	s, now, _ := aNet(t)
	s.readNet(t.Context(), []string{"garden-123456"}, now)
	net, _, err := s.netNow(t.Context(), "garden-123456", now)
	require.NoError(t, err)
	assert.Equal(t, int64(5_000_000), net.Out.Today)
	require.Len(t, net.Networks, 3)
	assert.Equal(t, []string{"g", "dgn", "shed"}, []string{net.Networks[0].Name, net.Networks[1].Name, net.Networks[2].Name}, "what sent most is first")
	assert.Equal(t, int64(4_000_000), networkOf(t, net, "g").Today)
	assert.Equal(t, int64(1_000_000), networkOf(t, net, "dgn").Hours[22])
	assert.Zero(t, networkOf(t, net, "shed").Today, "an empty network is there, and sent nothing")
	assert.Empty(t, net.Why)
}

// "yes" 「[Opus 5.6] to the network having an allowance: each its own.」
func TestANetworkIsRaisedAndTheOthersAreNot(t *testing.T) {
	netStandingIn(t, map[string]map[string]int64{netOut: {"2026-12-26T11:59:00Z": 40_000_000}})
	s, now, _ := aNet(t)
	s.readNet(t.Context(), []string{"garden-123456"}, now)
	code, said := pressNet(s, `{"project":"garden-123456","network":"g","more":true}`)
	require.Equal(t, http.StatusOK, code, said)
	var net Net
	require.NoError(t, json.Unmarshal([]byte(said), &net))
	assert.Equal(t, int64(netPerDay+netRaisedBy), networkOf(t, net, "g").PerDay)
	assert.Equal(t, int64(netPerDay), networkOf(t, net, "dgn").PerDay)
}

// 「[Opus 5.6] A machine that is gone still sent what it sent: its network is known from when it was there, and where it」
// 「[Opus 5.6] never was, that is said and not left out.」
func TestAMachineThatIsGoneIsNotLeftOut(t *testing.T) {
	netStandingIn(t, map[string]map[string]int64{netOut: {"2026-12-26T11:59:00Z/3": 6_000_000}})
	s, now, _ := aNet(t)
	s.readNet(t.Context(), []string{"garden-123456"}, now)
	net, _, err := s.netNow(t.Context(), "garden-123456", now)
	require.NoError(t, err)
	assert.Contains(t, net.Why, "machine 3")
	s.netMachines = map[string]string{"garden-123456/3": "dgn"}
	s.readNet(t.Context(), []string{"garden-123456"}, now)
	net, _, err = s.netNow(t.Context(), "garden-123456", now)
	require.NoError(t, err)
	assert.Empty(t, net.Why)
	assert.Equal(t, int64(6_000_000), networkOf(t, net, "dgn").Today)
}

// 「[Opus 5.6] aNet is usage let in at Google, at noon, and each mail ROOT got.」
func aNet(t *testing.T) (*Usage, time.Time, *[]string) {
	t.Helper()
	mails := &[]string{}
	s := onANode(t, func(node *Node) {
		node.GoogleToken = func(context.Context) (string, error) { return "let-in", nil }
		node.Tell = func(_ context.Context, subject, said string) error {
			*mails = append(*mails, subject+"\n"+said)
			return nil
		}
	})
	now := time.Date(2026, 12, 26, 12, 30, 0, 0, time.UTC)
	s.bills.clock = func() time.Time { return now }
	return s, now, mails
}

func pressNet(s *Usage, body string) (int, string) {
	w := httptest.NewRecorder()
	s.HandleNet(w, httptest.NewRequest(http.MethodPost, NetPath, strings.NewReader(body)))
	return w.Code, w.Body.String()
}

// "i expect to see two more rows, Net In, Net Out"
func TestAProjectsNetIsWhatGoogleCounted(t *testing.T) {
	asked := netStandingIn(t, map[string]map[string]int64{
		netIn: {"2026-12-26T12:10:00Z": 5_000_000, "2026-12-26T00:01:00Z": 900_000_000, "2026-12-25T23:59:00Z": 7},
		// 「[Opus 5.6] The minute that ends at midnight is yesterday's.」
		netOut: {"2026-12-26T11:59:00Z": 2_000_000, "2026-12-26T00:00:00Z": 3},
	})
	s, now, mails := aNet(t)
	s.readNet(t.Context(), []string{"garden-123456"}, now)
	net, read, err := s.netNow(t.Context(), "garden-123456", now)
	require.NoError(t, err)
	require.True(t, read)

	assert.Equal(t, int64(905_000_000), net.In.Today)
	assert.Equal(t, int64(5_000_000), net.In.Hours[23], "the hour now is in is the last")
	assert.Equal(t, int64(900_000_000), net.In.Hours[11])
	assert.Equal(t, int64(7), net.In.Hours[10])
	assert.Equal(t, int64(2_000_000), net.Out.Today)
	assert.Equal(t, int64(3), net.Out.Hours[10])
	assert.Equal(t, int64(netPerDay), networkOf(t, net, "g").Cap)
	assert.False(t, networkOf(t, net, "g").Full)
	assert.Equal(t, "Bearer let-in", (*asked)[0].Header.Get("Authorization"))
	assert.Empty(t, *mails, "ingress has no limit, so none is hit")

	said, err := json.Marshal(net.In)
	require.NoError(t, err)
	assert.NotContains(t, string(said), "cap", "nothing says a limit of ingress")
	assert.NotContains(t, string(said), "full")
}

// "or we hit it and that is also fine, but would warrant an alert."
func TestAnEgressThatHitsItsDayIsMailedOnceAndRaised(t *testing.T) {
	netStandingIn(t, map[string]map[string]int64{netOut: {"2026-12-26T11:59:00Z": 40_000_000}})
	s, now, mails := aNet(t)
	garden := []string{"garden-123456"}
	s.readNet(t.Context(), garden, now)
	s.readNet(t.Context(), garden, now)
	require.Len(t, *mails, 1)
	assert.Contains(t, (*mails)[0], "network g of garden-123456 sent 40 MB today")
	assert.Contains(t, (*mails)[0], "32 MB a day is OK")

	code, said := pressNet(s, `{"project":"garden-123456","network":"g","more":true}`)
	require.Equal(t, http.StatusOK, code, said)
	var net Net
	require.NoError(t, json.Unmarshal([]byte(said), &net))
	assert.Equal(t, int64(42_000_000), networkOf(t, net, "g").PerDay)
	assert.Equal(t, int64(netPerDay), networkOf(t, net, "g").Cap, "what is OK another day is as it was")
	assert.False(t, networkOf(t, net, "g").Full)

	tomorrow, _, err := s.netNow(t.Context(), garden[0], now.Add(24*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, int64(netPerDay), networkOf(t, tomorrow, "g").PerDay, "raised today is today's alone")

	code, said = pressNet(s, `{"project":"garden-123456","network":"g","per_day":39000000}`)
	require.Equal(t, http.StatusOK, code, said)
	require.NoError(t, json.Unmarshal([]byte(said), &net))
	assert.Equal(t, int64(39_000_000), networkOf(t, net, "g").Cap)
	assert.Equal(t, int64(39_000_000), networkOf(t, net, "g").PerDay, "said anew, it is what stands today")
	assert.True(t, networkOf(t, net, "g").Full)
	s.readNet(t.Context(), garden, now)
	assert.Len(t, *mails, 2, "another amount, hit again, is said again")
}

// 「[Opus 5.6] A mail that did not go is tried again at the next reading.」
func TestAnAlertThatDidNotGoIsTriedAgain(t *testing.T) {
	netStandingIn(t, map[string]map[string]int64{netOut: {"2026-12-26T11:59:00Z": 40_000_000}})
	s, now, mails := aNet(t)
	went := s.node.Tell
	s.node.Tell = func(context.Context, string, string) error { return errors.New("the mail service is away") }
	s.readNet(t.Context(), []string{"garden-123456"}, now)
	assert.Empty(t, *mails)
	s.node.Tell = went
	s.readNet(t.Context(), []string{"garden-123456"}, now)
	assert.Len(t, *mails, 1)
}

func TestAPressOnNetOutThatSaysNothingIsRefused(t *testing.T) {
	netStandingIn(t, nil)
	s, now, _ := aNet(t)
	s.readNet(t.Context(), []string{"garden-123456"}, now)
	for _, body := range []string{`{}`, `{"project":"garden-123456","network":"g"}`, `{"project":"garden-123456","network":"g","more":true,"per_day":5}`,
		`{"project":"garden-123456","network":"g","per_day":0}`, `{"project":"garden-123456","network":"g","per_day":2000000000000}`,
		`{"project":"garden-123456","more":true}`, `{"project":"garden-123456","network":"meadow","more":true}`, `{"project":"shed","network":"g","more":true}`, `no`} {
		code, said := pressNet(s, body)
		assert.Equal(t, http.StatusBadRequest, code, body+": "+said)
	}
}

// 「[Opus 5.6] A project no budget counts is there with its net, and its cost is said to be unknown. What Google」
// 「[Opus 5.6] refuses is said where it is shown.」
func TestTheNetStandsBesideWhatTheProjectCosts(t *testing.T) {
	netStandingIn(t, nil)
	s, now, _ := aNet(t)
	s.readNet(t.Context(), []string{"garden-123456", "shed"}, now)
	google := &Cloud{Projects: []CloudProject{{Name: "garden-123456", Cost: 0.01}, {Name: "meadow", Cost: 1}}}
	require.NoError(t, s.netInto(t.Context(), google, now))
	require.Len(t, google.Projects, 3)
	assert.NotNil(t, google.Projects[0].Net)
	assert.False(t, google.Projects[0].CostUnknown)
	assert.Nil(t, google.Projects[1].Net)
	assert.Equal(t, "shed", google.Projects[2].Name)
	assert.True(t, google.Projects[2].CostUnknown)
	assert.Contains(t, google.Projects[2].Net.Why, "Permission monitoring.timeSeries.list denied")
}
