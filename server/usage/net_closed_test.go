package usage

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 「[Opus 5.6] standingRules is what stands in garden-123456's networks as the test goes on. One of them is a person's.」
var standingRules struct {
	sync.Mutex
	rules   []netRule
	refuses bool
}

func rulesNow() []string {
	standingRules.Lock()
	defer standingRules.Unlock()
	var names []string
	for _, one := range standingRules.rules {
		names = append(names, one.Name)
	}
	slices.Sort(names)
	return names
}

// 「[Opus 5.6] computeStandingIn keeps rules as Google Compute Engine does, for a project of two networks.」
func computeStandingIn(t *testing.T) http.Handler {
	t.Helper()
	standingRules.Lock()
	defer standingRules.Unlock()
	standingRules.rules, standingRules.refuses = []netRule{{Name: "ssh-through-iap", Direction: "INGRESS"}}, false
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		standingRules.Lock()
		defer standingRules.Unlock()
		of := strings.TrimPrefix(r.URL.Path, "/compute/v1/projects/garden-123456/global/")
		switch {
		case of == "networks":
			said := `{"items":[{"id":"11","selfLink":"net/g"}],"nextPageToken":"more"}`
			if r.URL.Query().Get("pageToken") == "more" {
				said = `{"items":[{"id":"22","selfLink":"net/dgn"}]}`
			}
			_, _ = w.Write([]byte(said))
		case r.Method != http.MethodGet && standingRules.refuses:
			http.Error(w, "Required 'compute.firewalls.create' permission", http.StatusForbidden)
		case of == "firewalls" && r.Method == http.MethodPost:
			var one netRule
			if err := json.NewDecoder(r.Body).Decode(&one); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			standingRules.rules = append(standingRules.rules, one)
			_, _ = w.Write([]byte(`{"kind":"compute#operation"}`))
		case r.Method == http.MethodDelete:
			standingRules.rules = slices.DeleteFunc(standingRules.rules, func(one netRule) bool { return "firewalls/"+one.Name == of })
			_, _ = w.Write([]byte(`{"kind":"compute#operation"}`))
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"items": standingRules.rules})
		}
	})
}

// "the limit needs to be on the project, settable via usage"
func TestAProjectThatSentItsDayIsClosedAtGoogleAndOpensWhenRaised(t *testing.T) {
	netStandingIn(t, map[string]map[string]int64{netOut: {"2026-12-26T11:59:00Z": 40_000_000}})
	s, now, mails := aNet(t)
	garden := []string{"garden-123456"}
	s.readNet(t.Context(), garden, now)

	require.Equal(t, []string{"qntx-usage-11-v4", "qntx-usage-11-v6", "qntx-usage-22-v4", "qntx-usage-22-v6", "ssh-through-iap"}, rulesNow())
	standingRules.Lock()
	for _, one := range standingRules.rules[1:] {
		assert.Equal(t, "EGRESS", one.Direction)
		assert.Equal(t, 0, one.Priority, "a rule before it would let something out")
		assert.Equal(t, []netRuleAll{{Protocol: "all"}}, one.Denied)
	}
	standingRules.Unlock()
	net, _, err := s.netNow(t.Context(), garden[0], now)
	require.NoError(t, err)
	assert.True(t, net.Out.Closed)
	require.Len(t, *mails, 1)
	assert.Contains(t, (*mails)[0], "Google lets nothing out of it")

	code, said := pressNet(s, `{"project":"garden-123456","more":true}`)
	require.Equal(t, http.StatusOK, code, said)
	require.NoError(t, json.Unmarshal([]byte(said), &net))
	assert.False(t, net.Out.Closed)
	assert.Equal(t, []string{"ssh-through-iap"}, rulesNow(), "raised, it is open, and a person's rule stays")

	code, said = pressNet(s, `{"project":"garden-123456","per_day":1000000}`)
	require.Equal(t, http.StatusOK, code, said)
	assert.Len(t, rulesNow(), 5, "said lower than what went out, it closes at the press")
	s.readNet(t.Context(), garden, now.Add(24*time.Hour))
	assert.Equal(t, []string{"ssh-through-iap"}, rulesNow(), "another day, it is open")
}

// 「[Opus 5.6] A limit that did not close says so in the mail, in Usage and at the press.」
func TestAProjectGoogleDoesNotCloseIsSaidNotToBeStopped(t *testing.T) {
	netStandingIn(t, map[string]map[string]int64{netOut: {"2026-12-26T11:59:00Z": 40_000_000}})
	standingRules.Lock()
	standingRules.refuses = true
	standingRules.Unlock()
	s, now, mails := aNet(t)
	s.readNet(t.Context(), []string{"garden-123456"}, now)
	net, _, err := s.netNow(t.Context(), "garden-123456", now)
	require.NoError(t, err)
	assert.False(t, net.Out.Closed)
	assert.Contains(t, net.Why, "compute.firewalls.create")
	require.Len(t, *mails, 1)
	assert.Contains(t, (*mails)[0], "It is NOT stopped")

	code, said := pressNet(s, `{"project":"garden-123456","per_day":2000000}`)
	assert.Equal(t, http.StatusBadGateway, code, said)
}
