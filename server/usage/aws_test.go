package usage

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	am "github.com/teranos/QNTX/internal/config"
)

var beds = am.UsageConfig{AWS: am.UsageAWSConfig{Account: "123456789012", Budget: "monthly"}}

// 「[Opus 5.6] awsCounted is the budget as AWS last counted it at counted.」
func awsCounted(counted, cost string) string {
	return fmt.Sprintf(`{"Budget":{"TimeUnit":"MONTHLY","LastUpdatedTime":%d,"BudgetLimit":{"Amount":"50.0","Unit":"USD"},"CalculatedSpend":{"ActualSpend":{"Amount":"%s","Unit":"USD"}}}}`, at(counted).Unix(), cost)
}

// 「[Opus 5.6] The 1st of December 2026 is a Tuesday, so its week began in November.」
func TestADayAtAWSIsWhatTheMonthGrewBy(t *testing.T) {
	answers := map[string]string{}
	cloudsStandingIn(t, answers)
	s := onANode(t, nil)
	for _, one := range [][2]string{{"2026-11-29T20:00:00Z", "70"}, {"2026-11-30T09:00:00Z", "72"}, {"2026-11-30T20:00:00Z", "74"}, {"2026-12-01T10:00:00Z", "2"}, {"2026-12-02T09:00:00Z", "3"}, {"2026-12-02T10:00:00Z", "3.5"}} {
		answers[""] = awsCounted(one[0], one[1])
		s.readUsageClouds(t.Context(), beds, at(one[0]))
	}
	said := s.cloudsNow(t.Context(), at("2026-12-02T12:00:00Z"))["AWS"]
	assert.Equal(t, Each{Day: 1.5, Week: 7.5, Month: 3.5}, said.Rate.Took)
	assert.Equal(t, said.Rate.Took, said.Projects[0].Rate.Took)
	assert.Empty(t, said.Why)
	assert.Equal(t, Each{Week: 7.5, Month: 3.5}, s.cloudsNow(t.Context(), at("2026-12-03T00:01:00Z"))["AWS"].Rate.Took)
}

func TestAMonthAWSDidNotCountYetTakesNothingOfTheOneBefore(t *testing.T) {
	answers := map[string]string{"": awsCounted("2026-11-30T20:00:00Z", "74")}
	cloudsStandingIn(t, answers)
	s := onANode(t, nil)
	now := at("2026-12-01T03:00:00Z")
	s.readUsageClouds(t.Context(), beds, now)
	said := s.cloudsNow(t.Context(), now)["AWS"]
	assert.Equal(t, Each{}, said.Rate.Took)
	assert.Zero(t, said.Cost)
}

func TestAMaxPressedAtAWSStandsOnWhatItWasPressedOn(t *testing.T) {
	cloudsStandingIn(t, map[string]string{"": awsCounted("2026-12-02T09:00:00Z", "3")})
	s := onANode(t, nil)
	now := at("2026-12-02T12:00:00Z")
	assert.Equal(t, http.StatusBadRequest, pressRate(s, `{"cloud":"AWS","project":"","per":"week","amount":7}`).Code, "AWS was not asked yet")
	s.readUsageClouds(t.Context(), beds, now)
	for _, body := range []string{`{"cloud":"AWS","project":"123456789012","per":"week","amount":7}`, `{"cloud":"AWS","project":"","per":"month","amount":0}`} {
		require.Equal(t, http.StatusOK, pressRate(s, body).Code)
	}
	said := s.cloudsNow(t.Context(), now)["AWS"]
	assert.Equal(t, Each{}, said.Rate.Of, "0 takes the budget's max off")
	assert.Equal(t, Each{Week: 7, Month: 50}, said.Projects[0].Rate.Of)
	assert.Equal(t, Week, said.Projects[0].Rate.Last)
	assert.Equal(t, http.StatusBadRequest, pressRate(s, `{"cloud":"AWS","project":"shed","per":"day","amount":1}`).Code)
}

func TestACostThatMovedWhileItsTimeDidNotIsSaid(t *testing.T) {
	answers := map[string]string{"": awsCounted("2026-12-02T09:00:00Z", "3")}
	cloudsStandingIn(t, answers)
	s := onANode(t, nil)
	now := at("2026-12-02T12:00:00Z")
	s.readUsageClouds(t.Context(), beds, now)
	s.readUsageClouds(t.Context(), beds, now)
	assert.NotContains(t, s.cloudsNow(t.Context(), now)["AWS"].Why, "is not known", "the same cost at the same time is one count, asked twice")
	answers[""] = awsCounted("2026-12-02T09:00:00Z", "4")
	s.readUsageClouds(t.Context(), beds, now)
	said := s.cloudsNow(t.Context(), now)["AWS"]
	assert.Contains(t, said.Why, "is not known")
	assert.InDelta(t, 3, said.Cost, 0.001, "what was read before stands")
}

func TestABudgetThatDoesNotSayWhenItWasCountedIsNotRead(t *testing.T) {
	cloudsStandingIn(t, map[string]string{"": `{"Budget":{"TimeUnit":"MONTHLY"}}`})
	s := onANode(t, nil)
	s.readUsageClouds(t.Context(), beds, at("2026-12-02T12:00:00Z"))
	assert.Contains(t, s.cloudsNow(t.Context(), at("2026-12-02T12:00:00Z"))["AWS"].Why, "does not say when")
}
