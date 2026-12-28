package usage

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	am "github.com/teranos/QNTX/internal/config"
)

// 「[Opus 5.6] cloudflareStandingIn answers as Cloudflare's GraphQL does, with what answer says at that moment.」
func cloudflareStandingIn(t *testing.T, answer *string) *[]string {
	t.Helper()
	asked := &[]string{}
	served := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/accounts" {
			_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"a-0","name":"Creek"},{"id":"a-1","name":"Pond"}]}`))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/accounts/") {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":9109,"message":"Unauthorized to access requested resource"}]}`))
			return
		}
		var body struct {
			Variables map[string]string `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		*asked = append(*asked, r.Header.Get("Authorization")+" "+body.Variables["account"]+" "+body.Variables["month"]+" "+body.Variables["hours"]+" "+body.Variables["minutes"])
		_, _ = w.Write([]byte(*answer))
	}))
	at := cloudflareAPI
	cloudflareAPI = served.URL
	t.Cleanup(func() { served.Close(); cloudflareAPI = at })
	return asked
}

func rowsRead(at string, n int) string {
	return fmt.Sprintf(`{"dimensions":{"at":%q,"namespaceId":"n-1","objectId":"o-1","name":"garden"},"sum":{"rowsRead":%d}}`, at, n)
}

// 「[Opus 5.6] theClimb is what Cloudflare counted of 2026-12-26 by noon: a usual day until 11:00, and from then on an alarm」
// 「[Opus 5.6] an hour that read every row there was.」
func theClimb() string {
	var days, hours, last []string
	for i, n := range []int{138_684, 131_293, 148_596, 150_449, 136_390, 132_891, 145_106} {
		days = append(days, rowsRead(fmt.Sprintf("2026-12-%d", 19+i), n))
	}
	days = append(days, rowsRead("2026-12-26", 364_234))
	for hour := range 11 {
		hours = append(hours, rowsRead(fmt.Sprintf("2026-12-26T%02d:00:00Z", hour), 13_228))
	}
	hours = append(hours, rowsRead("2026-12-26T11:00:00Z", 218_720))
	last = append(last, rowsRead("2026-12-26T10:55:00Z", 9_000_000), rowsRead("2026-12-26T11:15:00Z", 212_420), rowsRead("2026-12-26T11:55:00Z", 6_300))
	return `{"data":{"viewer":{"accounts":[{"rowDays":[` + strings.Join(days, ",") + `],"rowHours":[` + strings.Join(hours, ",") + `],"rowLast":[` + strings.Join(last, ",") + `],
		"askDays":[{"dimensions":{"at":"2026-12-26","namespaceId":"n-1","objectId":"o-1","name":"garden","scriptName":"garden"},"sum":{"requests":3000}},
			{"dimensions":{"at":"2026-12-23","namespaceId":"n-2","objectId":"o-2","name":"shed","scriptName":"shed"},"sum":{"requests":5}}],
		"stored":[{"dimensions":{"at":"2026-12-25","namespaceId":"n-1"},"max":{"storedBytes":21000000}},{"dimensions":{"at":"2026-12-26","namespaceId":"n-1"},"max":{"storedBytes":22400000}}]}]}},"errors":null}`
}

var aGarden = am.UsageCloudflareConfig{Account: "a-1", TokenRef: "env:CLOUDFLARE_USAGE_TOKEN"}

func limitNamed(t *testing.T, said *Cloudflare, name string) CloudflareLimit {
	t.Helper()
	require.NotNil(t, said)
	for _, one := range said.Limits {
		if one.Name == name {
			return one
		}
	}
	t.Fatalf("no %s in %+v", name, said)
	return CloudflareLimit{}
}

// "and i wish Cloudflare has a usage section in QNTX Usage, becaseu this isnt working for me"
func TestALimitSaysWhatAWholeDayTakesAnHourIntoTheClimb(t *testing.T) {
	t.Setenv("CLOUDFLARE_USAGE_TOKEN", "let-in")
	answer := theClimb()
	asked := cloudflareStandingIn(t, &answer)
	s := onANode(t, nil)
	s.readCloudflare(t.Context(), aGarden, at("2026-12-26T12:00:00Z"))
	require.Equal(t, []string{"Bearer let-in a-1 2026-11-26 2026-12-25T13:00:00Z 2026-12-26T11:00:00Z"}, *asked)

	said := s.cloudflareNow()
	assert.Empty(t, said.Why)
	assert.Equal(t, "Pond", said.Name)
	assert.Equal(t, "2026-12-27T00:00:00Z", said.Until)
	read := limitNamed(t, said, "Rows read")
	assert.InDelta(t, 364_234, read.Took, 0.1)
	assert.InDelta(t, 5_249_280, *read.Rate, 0.1, "more than the 5,000,000 of a day, at 7% of today")
	assert.InDelta(t, 138_684, *read.Before, 0.1)
	stored := limitNamed(t, said, "Stored")
	assert.InDelta(t, 22.4, stored.Took, 0.01)
	assert.Nil(t, stored.Rate)

	// "i would want to know per object"
	require.Len(t, said.Objects, 2)
	garden, shed := said.Objects[0], said.Objects[1]
	assert.Equal(t, []string{"garden", "shed"}, []string{garden.Name, shed.Name})
	assert.Equal(t, []string{"", "2026-12-23"}, []string{garden.Last, shed.Last})
	assert.Empty(t, shed.Limits, "quiet for days, it took nothing")
	its := map[string]CloudflareTook{}
	for _, one := range garden.Limits {
		its[one.Name] = one
	}
	assert.InDelta(t, 364_234, its["Rows read"].Took, 0.1)
	assert.InDelta(t, 13_228, its["Rows read"].Hours[21], 0.1)
	assert.InDelta(t, 218_720, its["Rows read"].Hours[22], 0.1, "the hour before the one now is in")
	assert.InDelta(t, 138_684, *its["Rows read"].Before, 0.1)
	assert.InDelta(t, 22.4, its["Stored"].Took, 0.01, "its namespace's")
}

func TestWhatWasCountedStandsWithoutTheNameOfTheAccount(t *testing.T) {
	t.Setenv("CLOUDFLARE_USAGE_TOKEN", "let-in")
	answer := theClimb()
	cloudflareStandingIn(t, &answer)
	s := onANode(t, nil)
	s.readCloudflare(t.Context(), am.UsageCloudflareConfig{Account: "a-2", TokenRef: aGarden.TokenRef}, at("2026-12-26T12:00:00Z"))
	assert.Equal(t, "a-2", s.cloudflareNow().Name)
	assert.Contains(t, s.cloudflareNow().Why, "no name for the account")
	assert.InDelta(t, 364_234, limitNamed(t, s.cloudflareNow(), "Rows read").Took, 0.1)
}

// 「[Opus 5.6] Two objects of one Worker: each is there by its name, and what they store together is with neither.」
func TestTwoObjectsOfOneWorkerAreEachThere(t *testing.T) {
	t.Setenv("CLOUDFLARE_USAGE_TOKEN", "let-in")
	object := func(id, name string, n int) string {
		return fmt.Sprintf(`{"dimensions":{"at":"2026-12-26","namespaceId":"n-1","objectId":%q,"name":%q,"scriptName":"garden"},"sum":{"requests":%d}}`, id, name, n)
	}
	answer := `{"data":{"viewer":{"accounts":[{"askDays":[` + object("o-1", "north", 40) + `,` + object("o-2", "south", 900) + `],
		"stored":[{"dimensions":{"at":"2026-12-26","namespaceId":"n-1"},"max":{"storedBytes":7000000}}]}]}}}`
	cloudflareStandingIn(t, &answer)
	s := onANode(t, nil)
	s.readCloudflare(t.Context(), aGarden, at("2026-12-26T12:00:00Z"))
	said := map[string]float64{}
	for _, one := range s.cloudflareNow().Objects {
		require.Len(t, one.Limits, 1)
		said[one.Name+" "+one.Limits[0].Name] = one.Limits[0].Took
	}
	assert.Equal(t, map[string]float64{"north DO requests": 40, "south DO requests": 900, "garden Stored": 7}, said)
}

// 「[Opus 5.6] A Worker that has an answer in its last minutes is not down, and one that failed for a minute is not yet.」
func TestAWorkerThatOnlyFailsIsDownSinceItsLastAnswer(t *testing.T) {
	minute := func(at, worker, status string) string {
		return fmt.Sprintf(`{"dimensions":{"at":"2026-12-28T%s:00Z","scriptName":%q,"status":%q},"sum":{"requests":2}}`, at, worker, status)
	}
	t.Setenv("CLOUDFLARE_USAGE_TOKEN", "let-in")
	answer := `{"data":{"viewer":{"accounts":[{"runLast":[` + strings.Join([]string{
		minute("00:01", "garden", "success"), minute("00:01", "garden", "scriptThrewException"), minute("00:02", "garden", "scriptThrewException"),
		minute("00:05", "garden", "scriptThrewException"), minute("00:03", "shed", "scriptThrewException"), minute("00:04", "shed", "success"),
		minute("00:05", "pond", "scriptThrewException"),
	}, ",") + `]}]}}}`
	cloudflareStandingIn(t, &answer)
	s := onANode(t, nil)
	s.readCloudflare(t.Context(), aGarden, at("2026-12-28T00:06:00Z"))
	assert.Equal(t, []CloudflareDown{{Worker: "garden", Since: "2026-12-28T00:02:00Z"}}, s.cloudflareNow().Down)
}

func TestROOTIsToldOnceADayOfALimitTodayDoesNotFitIn(t *testing.T) {
	t.Setenv("CLOUDFLARE_USAGE_TOKEN", "let-in")
	took := func(day string, today, lastHour int) string {
		return `{"data":{"viewer":{"accounts":[{"rowDays":[` + rowsRead(day, today) + `],"rowLast":[` + rowsRead(day+"T00:30:00Z", lastHour) + `],
			"askDays":[{"dimensions":{"at":"` + day + `","namespaceId":"n-1","objectId":"o-1","name":"garden","scriptName":"garden"},"sum":{"requests":1}}]}]}}}`
	}
	answer := took("2026-12-27", 212_799, 212_799)
	cloudflareStandingIn(t, &answer)
	var mails []string
	s := onANode(t, func(node *Node) {
		node.Tell = func(_ context.Context, subject, said string) error {
			mails = append(mails, subject+"\n"+said)
			return nil
		}
	})
	s.readCloudflare(t.Context(), aGarden, at("2026-12-27T01:00:00Z"))
	s.readCloudflare(t.Context(), aGarden, at("2026-12-27T01:05:00Z"))
	require.Len(t, mails, 1)
	assert.Contains(t, mails[0], "Rows read at Cloudflare does not last today")
	assert.Contains(t, mails[0], "At this rate it is used up at 23:29 UTC.")
	assert.Contains(t, mails[0], "garden took 212799 of it.")

	answer = took("2026-12-28", 2_500, 2_500)
	s.readCloudflare(t.Context(), aGarden, at("2026-12-28T01:00:00Z"))
	assert.Len(t, mails, 1, "a day that fits is no mail")
}

// 「[Opus 5.6] GraphQL refuses with 200. What was said before stands beside why, and yesterday's does not.」
func TestCloudflareNotReadSaysWhyAndKeepsWhatItSaidToday(t *testing.T) {
	t.Setenv("CLOUDFLARE_USAGE_TOKEN", "let-in")
	answer := theClimb()
	cloudflareStandingIn(t, &answer)
	s := onANode(t, nil)
	s.readCloudflare(t.Context(), aGarden, at("2026-12-26T12:00:00Z"))
	answer = `{"data":null,"errors":[{"message":"not authorized for that account"}]}`
	s.readCloudflare(t.Context(), aGarden, at("2026-12-26T12:05:00Z"))
	assert.Contains(t, s.cloudflareNow().Why, "not authorized for that account")
	assert.InDelta(t, 364_234, limitNamed(t, s.cloudflareNow(), "Rows read").Took, 0.1)
	s.readCloudflare(t.Context(), aGarden, at("2026-12-27T00:05:00Z"))
	assert.Empty(t, s.cloudflareNow().Limits)
	assert.Contains(t, s.cloudflareNow().Why, "not authorized for that account")
}

// "this one costs money ?"
func TestTheTokenIsReadOnceAndAgainOnceCloudflareRefuses(t *testing.T) {
	t.Setenv("CLOUDFLARE_USAGE_TOKEN", "first")
	answer := theClimb()
	asked := cloudflareStandingIn(t, &answer)
	s := onANode(t, nil)
	reads := func(at5 string) string {
		s.readCloudflare(t.Context(), aGarden, at(at5))
		return strings.Fields((*asked)[len(*asked)-1])[1]
	}
	assert.Equal(t, "first", reads("2026-12-26T12:00:00Z"))
	t.Setenv("CLOUDFLARE_USAGE_TOKEN", "second")
	assert.Equal(t, "first", reads("2026-12-26T12:05:00Z"))
	answer = `{"data":null,"errors":[{"message":"Authentication error"}]}`
	assert.Equal(t, "first", reads("2026-12-26T12:10:00Z"))
	assert.Equal(t, "second", reads("2026-12-26T12:15:00Z"))
}

func TestANodeThatNamesNoAccountSaysNothingOfCloudflare(t *testing.T) {
	s := onANode(t, nil)
	s.WatchCloudflare(am.UsageConfig{})
	assert.Nil(t, s.cloudflareNow())
}
