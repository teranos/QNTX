package usage

// "max rate: X day | Y week | Z month"
// 「[Opus 5.6] The most a project at a cloud may cost a day, a week and a month, in dollars: three limits of their own,」
// 「[Opus 5.6] and the same three for who is billed. Each cloud says where its own are kept, and what they do.」

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/teranos/QNTX/internal/governance"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] RatePath is where a max is said.」
const RatePath = "/api/usage/rate"

const (
	Day   = "day"
	Week  = "week"
	Month = "month"
)

// 「[Opus 5.6] Pers is every length a max is of, the shortest first.」
var Pers = []string{Day, Week, Month}

// 「[Opus 5.6] Each is an amount in dollars for a day, a week and a month.」
type Each struct {
	Day   float64 `json:"day"`
	Week  float64 `json:"week"`
	Month float64 `json:"month"`
}

// 「[Opus 5.6] Rate is what may be spent, 0 being no max, what was spent so far, and which max was pressed last.」
type Rate struct {
	Of   Each   `json:"of"`
	Took Each   `json:"took"`
	Last string `json:"last"`
}

// 「[Opus 5.6] Began is when the day, week or month now is in began, by UTC. A week begins on Monday.」
func Began(per string, now time.Time) time.Time {
	now = now.UTC()
	switch per {
	case Week:
		monday, _ := usageWeek(now)
		return monday
	case Month:
		return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	}
	return now.Truncate(24 * time.Hour)
}

// 「[Opus 5.6] SetsRate keeps a max of project, or of who is billed where project is empty. What it does not take it」
// 「[Opus 5.6] says as refused.」
type SetsRate func(ctx context.Context, project, per string, amount float64) (refused string, err error)

// 「[Opus 5.6] setsRate is what keeps a max at cloud; nil is that the node keeps none there.」
func (s *Usage) setsRate(cloud string) SetsRate {
	return map[string]SetsRate{"Google": s.node.GoogleRate, "Azure": s.azureRate, "AWS": s.awsRate}[cloud]
}

// 「[Opus 5.6] HandleRate is a press on a max: POST {"cloud", "project", "per", "amount"}, amount in dollars, 0 taking it」
// 「[Opus 5.6] off, and no project being who is billed. No line names this path, so ROOT alone reaches it.」
func (s *Usage) HandleRate(w http.ResponseWriter, r *http.Request) {
	if !s.node.Method(w, r, http.MethodPost) {
		return
	}
	var asked struct {
		Cloud   string   `json:"cloud"`
		Project string   `json:"project"`
		Per     string   `json:"per"`
		Amount  *float64 `json:"amount"`
	}
	if err := json.NewDecoder(r.Body).Decode(&asked); err != nil || asked.Amount == nil || *asked.Amount < 0 || !slices.Contains(Pers, asked.Per) {
		s.usageRefused(w, governance.Say("a-max-is-an-amount-a-day-a-week"), cmp.Or(err, errors.New("it said another")))
		return
	}
	sets := s.setsRate(asked.Cloud)
	if sets == nil {
		s.usageRefused(w, governance.Say("the-node-keeps-no-max-at", "cloud", asked.Cloud), "nothing here sets one there")
		return
	}
	of := cmp.Or(asked.Project, asked.Cloud)
	refused, err := sets(context.WithoutCancel(r.Context()), asked.Project, asked.Per, *asked.Amount)
	if err != nil {
		s.node.Failed(w, err, governance.Say("the-max-of-was-not-kept", "project", of), http.StatusInternalServerError)
		return
	}
	if refused != "" {
		s.usageRefused(w, governance.Say("the-max-of-was-not-kept", "project", of), refused)
		return
	}
	s.logger.Named("usage").Infow("A max was said", "cloud", asked.Cloud, "project", asked.Project, "per", asked.Per, "amount", *asked.Amount)
	s.answer(w, asked)
}
