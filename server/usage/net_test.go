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

// 「[Opus 5.6] netStandingIn answers as Google Monitoring does for garden-123456: minutes ending at, by way.」
func netStandingIn(t *testing.T, said map[string]map[string]int64) *[]*http.Request {
	t.Helper()
	asked := &[]*http.Request{}
	closing := computeStandingIn(t)
	served := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/compute/") {
			closing.ServeHTTP(w, r)
			return
		}
		*asked = append(*asked, r)
		if !strings.Contains(r.URL.Path, "garden-123456") {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("Permission monitoring.timeSeries.list denied"))
			return
		}
		for way, minutes := range said {
			if !strings.Contains(r.URL.Query().Get("filter"), "/"+way+"_bytes_count") {
				continue
			}
			var points []string
			for at, bytes := range minutes {
				points = append(points, fmt.Sprintf(`{"interval":{"endTime":%q},"value":{"int64Value":"%d"}}`, at, bytes))
			}
			_, _ = fmt.Fprintf(w, `{"timeSeries":[{"points":[%s]}]}`, strings.Join(points, ","))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	at, compute, looks := googleMonitoring, googleCompute, netLooksEvery
	googleMonitoring, googleCompute, netLooksEvery = served.URL, served.URL, time.Millisecond
	t.Cleanup(func() { served.Close(); googleMonitoring, googleCompute, netLooksEvery = at, compute, looks })
	return asked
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
	assert.Equal(t, int64(netPerDay), net.Out.Cap)
	assert.False(t, net.Out.Full)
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
	assert.Contains(t, (*mails)[0], "garden-123456 sent 40 MB today")
	assert.Contains(t, (*mails)[0], "32 MB a day is OK")

	code, said := pressNet(s, `{"project":"garden-123456","more":true}`)
	require.Equal(t, http.StatusOK, code, said)
	var net Net
	require.NoError(t, json.Unmarshal([]byte(said), &net))
	assert.Equal(t, int64(42_000_000), net.Out.PerDay)
	assert.Equal(t, int64(netPerDay), net.Out.Cap, "what is OK another day is as it was")
	assert.False(t, net.Out.Full)

	tomorrow, _, err := s.netNow(t.Context(), garden[0], now.Add(24*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, int64(netPerDay), tomorrow.Out.PerDay, "raised today is today's alone")

	code, said = pressNet(s, `{"project":"garden-123456","per_day":39000000}`)
	require.Equal(t, http.StatusOK, code, said)
	require.NoError(t, json.Unmarshal([]byte(said), &net))
	assert.Equal(t, int64(39_000_000), net.Out.Cap)
	assert.Equal(t, int64(39_000_000), net.Out.PerDay, "said anew, it is what stands today")
	assert.True(t, net.Out.Full)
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
	for _, body := range []string{`{}`, `{"project":"garden-123456"}`, `{"project":"garden-123456","more":true,"per_day":5}`,
		`{"project":"garden-123456","per_day":0}`, `{"project":"garden-123456","per_day":2000000000000}`, `{"project":"shed","more":true}`, `no`} {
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
