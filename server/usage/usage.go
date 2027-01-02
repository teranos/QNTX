package usage

// "and the one running out first on top"
// 「[Fable 5.2] What the Usage element in QNTX-Web reads, and its presses: GitHub's bill by repository against its」
// 「[Fable 5.2] ceiling a week (github.go), what Claude Code says of its week, and what Sentry took. The three」
// 「[Fable 5.2] are never added together. Sentry is asked over the network, so it is a read of its own.」

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/internal/sacred"
	errors "github.com/teranos/sacred-error"
)

const (
	Path       = "/api/usage"
	SentryPath = "/api/usage/sentry"
	// 「[Fable 5.2] RepoPath is where a repository is given more this week, or paused at its ceiling.」
	RepoPath = "/api/usage/repo"
	// 「[Fable 5.2] LimitPath is where the ceiling of every repository is said.」
	LimitPath = "/api/usage/limit"
	// 「[Fable 5.2] usageMostCents is the highest ceiling taken: $1000 a week is a slip of the hand.」
	usageMostCents = 100_000
)

// 「[Fable 5.2] usageClaude is each week Claude Code says, as ug posts it, and how the element names it.」
var usageClaude = []struct{ window, name string }{{"seven_day", "All models"}, {"fable_week", "Fable"}}

// 「[Fable 5.2] usageJob is what one job of a repository was billed this week.」
type usageJob struct {
	Name    string  `json:"name"`
	Billed  float64 `json:"billed"`
	Runs    int     `json:"runs"`
	Longest int     `json:"longest"`
}

// 「[Fable 5.2] usageRepo is one repository: what it is billed this week, of what, and the last hours in minutes.」
type usageRepo struct {
	Repo   string  `json:"repo"`
	Name   string  `json:"name"`
	Billed float64 `json:"billed"`
	// 「[Fable 5.2] Each is its ceiling a week from now on, Ceiling that with what was given on top this week.」
	Each    float64              `json:"each"`
	Ceiling float64              `json:"ceiling"`
	Hit     bool                 `json:"hit"`
	Paused  bool                 `json:"paused"`
	Hours   [usageHoursDrawn]int `json:"hours"`
	PerDay  float64              `json:"per_day"`
	Jobs    []usageJob           `json:"jobs"`
	// 「[Fable 5.2] NotDone is why its workflows are not switched as its ceiling says, where they are not.」
	NotDone string `json:"not_done,omitempty"`
}

// 「[Fable 5.2] usageOwner is one organization or person: the month GitHub bills it, and its repositories.」
type usageOwner struct {
	Name   string   `json:"name"`
	Billed float64  `json:"billed"`
	Gross  float64  `json:"gross"`
	Max    *float64 `json:"max"`
	// 「[Fable 5.2] PerDay is what its repositories that may still run were billed in the last day.」
	PerDay float64     `json:"per_day"`
	Until  string      `json:"until"`
	ReadAt string      `json:"read_at,omitempty"`
	Why    string      `json:"why,omitempty"`
	Repos  []usageRepo `json:"repos"`
}

type usageGitHubSaid struct {
	Owners []usageOwner `json:"owners"`
	Each   float64      `json:"each"`
	Gives  float64      `json:"gives"`
	Until  string       `json:"until"`
	Why    string       `json:"why,omitempty"`
}

// 「[Fable 5.2] usageWindow is a week of Claude Code: how much of it is used, and what each of the last hours added.」
type usageWindow struct {
	Name   string  `json:"name"`
	Used   float64 `json:"used"`
	PerDay float64 `json:"per_day"`
	// "what we want to see, is not a simple per day, but compared to previous weeks"
	// 「[Opus 5.6] Baseline is what a day of the weeks before used; not said where none of them was read.」
	Baseline *float64                 `json:"baseline,omitempty"`
	Until    string                   `json:"until"`
	ReadAt   string                   `json:"read_at"`
	Hours    [usageHoursDrawn]float64 `json:"hours"`
}

type usageClaudeSaid struct {
	Windows []usageWindow `json:"windows"`
	Why     string        `json:"why,omitempty"`
	// 「[Opus 5.6] Logins is each namespace's one-year login; LoginsWhy is why they were not read.」
	Logins    any    `json:"logins"`
	LoginsWhy string `json:"logins_why,omitempty"`
}

// 「[Fable 5.2] hourOf is which of the last hours at is in, the last the hour now is in; -1 is none of them.」
func hourOf(at, now time.Time) int {
	first := now.UTC().Truncate(time.Hour).Add(-(usageHoursDrawn - 1) * time.Hour)
	if at.Before(first) {
		return -1
	}
	if hour := int(at.Sub(first) / time.Hour); hour < usageHoursDrawn {
		return hour
	}
	return -1
}

// 「[Fable 5.2] minuteBilled is what a minute of a repository on one system was billed on day. A day the bill does」
// 「[Fable 5.2] not have yet is billed as its latest day was.」
func (r *repoBill) minuteBilled(day, os string) float64 {
	if r == nil {
		return 0
	}
	if price, said := r.minutes[minuteKey(day, os)]; said && price.quantity > 0 {
		return price.net / price.quantity
	}
	latest, billed := "", 0.0
	for key, price := range r.minutes {
		on, system, _ := strings.Cut(key, " ")
		if system == os && on > latest && price.quantity > 0 {
			latest, billed = on, price.net/price.quantity
		}
	}
	return billed
}

// 「[Fable 5.2] usageGitHubNow is GitHub's bill as last read, against the ceilings as they stand.」
func (s *Usage) usageGitHubNow(ctx context.Context, now time.Time) (usageGitHubSaid, error) {
	now = now.UTC()
	monday, next := usageWeek(now)
	week := monday.Format(time.DateOnly)
	said := usageGitHubSaid{Owners: []usageOwner{}, Gives: usageGives / 100.0, Until: next.Format(time.RFC3339)}
	if _, asks := s.usageGitHub(); !asks {
		said.Why = "this node does not sign as the GitHub App, so it reads no bill and holds no repository"
		return said, nil
	}
	ceilings, err := s.ceilings(ctx, week)
	if err != nil {
		return said, err
	}
	said.Each = float64(ceilings.each) / 100
	paused, err := s.usagePaused(ctx, week)
	if err != nil {
		return said, err
	}
	s.bills.mu.Lock()
	bills, notDone := slices.Clone(s.bills.owners), s.bills.notDone
	s.bills.mu.Unlock()
	if len(bills) == 0 {
		said.Why = "GitHub's bill is not read yet"
	}
	repos := map[string]*usageRepo{}
	billOfRepo := map[string]*repoBill{}
	for i, bill := range bills {
		// 「[Fable 5.2] A bill read last week says nothing of this one: nothing is at its ceiling by it.」
		ofThisWeek := !bill.readAt.Before(monday)
		if !ofThisWeek && bill.why == "" {
			bills[i].why = "GitHub's bill of this week is not read yet"
		}
		for name, one := range bill.repos {
			repo := bill.name + "/" + name
			billOfRepo[repo] = one
			if ofThisWeek && one.week > 0 {
				repos[repo] = &usageRepo{Billed: one.week}
			}
		}
	}
	// 「[Fable 5.2] One paused, or not switched as it should be, is there to be seen, billed this week or not.」
	for repo := range notDone {
		if repos[repo] == nil {
			repos[repo] = &usageRepo{}
		}
	}
	for repo := range paused {
		if repos[repo] == nil {
			repos[repo] = &usageRepo{}
		}
	}
	if err := s.usageJobsInto(ctx, repos, billOfRepo, monday, now); err != nil {
		return said, err
	}
	for _, bill := range bills {
		owner := usageOwner{Name: bill.name, Billed: bill.billed, Gross: bill.gross, Why: bill.why, Repos: []usageRepo{},
			Until: time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)}
		if bill.hasMax {
			most := bill.max
			owner.Max = &most
		}
		if !bill.readAt.IsZero() {
			owner.ReadAt = bill.readAt.UTC().Format(time.RFC3339)
		}
		for repo, one := range repos {
			of, name, _ := strings.Cut(repo, "/")
			if of != bill.name {
				continue
			}
			one.Repo, one.Name = repo, name
			one.Each, one.Ceiling = float64(ceilings.base(repo))/100, float64(ceilings.of(repo))/100
			one.Hit = !bill.person && atCeiling(one.Billed, ceilings.of(repo))
			one.Paused = paused[repo]
			one.NotDone = notDone[repo]
			if !one.Hit && !one.Paused {
				owner.PerDay += one.PerDay
			}
			owner.Repos = append(owner.Repos, *one)
		}
		// "the one running out first on top"
		slices.SortFunc(owner.Repos, func(a, b usageRepo) int {
			switch {
			case a.Billed/a.Ceiling > b.Billed/b.Ceiling:
				return -1
			case a.Billed/a.Ceiling < b.Billed/b.Ceiling:
				return 1
			}
			return strings.Compare(a.Name, b.Name)
		})
		said.Owners = append(said.Owners, owner)
	}
	slices.SortFunc(said.Owners, func(a, b usageOwner) int {
		switch {
		case a.Billed > b.Billed:
			return -1
		case a.Billed < b.Billed:
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return said, nil
}

// 「[Fable 5.2] usageJobsInto adds each repository's jobs: the last hours in minutes, what the last day was billed,」
// 「[Fable 5.2] and what each job was billed this week, the dearest first.」
func (s *Usage) usageJobsInto(ctx context.Context, repos map[string]*usageRepo, bills map[string]*repoBill, monday, now time.Time) error {
	day := now.Add(-usageHoursDrawn * time.Hour)
	since := monday
	if day.Before(since) {
		since = day
	}
	rows, err := s.nodeDB.QueryContext(ctx, `SELECT repo, name, os, ended, minutes FROM usage_jobs WHERE ended >= ?`, since.Format(time.RFC3339))
	if err != nil {
		return errors.Wrap(err, "the jobs of this week were not read")
	}
	defer rows.Close()
	jobs := map[string]map[string]*usageJob{}
	for rows.Next() {
		var repo, name, os, ended string
		var minutes int
		if err := rows.Scan(&repo, &name, &os, &ended, &minutes); err != nil {
			return errors.Wrap(err, "a job did not read")
		}
		at, err := time.Parse(time.RFC3339, ended)
		if err != nil {
			return errors.Wrapf(err, "a job of %s ended at %q, which is no time", repo, ended)
		}
		one, known := repos[repo]
		if !known {
			one = &usageRepo{}
			repos[repo] = one
		}
		billed := bills[repo].minuteBilled(at.Format(time.DateOnly), os) * float64(minutes)
		if hour := hourOf(at, now); hour >= 0 {
			one.Hours[hour] += minutes
		}
		if !at.Before(day) {
			one.PerDay += billed
		}
		if at.Before(monday) {
			continue
		}
		if jobs[repo] == nil {
			jobs[repo] = map[string]*usageJob{}
		}
		job, known := jobs[repo][name]
		if !known {
			job = &usageJob{Name: name}
			jobs[repo][name] = job
		}
		job.Billed += billed
		job.Runs++
		job.Longest = max(job.Longest, minutes)
	}
	if err := rows.Err(); err != nil {
		return errors.Wrap(err, "not every job of this week was read")
	}
	for repo, one := range repos {
		one.Jobs = []usageJob{}
		for _, job := range jobs[repo] {
			one.Jobs = append(one.Jobs, *job)
		}
		slices.SortFunc(one.Jobs, func(a, b usageJob) int {
			switch {
			case a.Billed > b.Billed:
				return -1
			case a.Billed < b.Billed:
				return 1
			}
			return strings.Compare(a.Name, b.Name)
		})
	}
	return nil
}

// 「[Fable 5.2] usagePaused is each repository ROOT pressed Pause on this week.」
func (s *Usage) usagePaused(ctx context.Context, week string) (map[string]bool, error) {
	rows, err := s.nodeDB.QueryContext(ctx, `SELECT repo FROM usage_hits WHERE week = ? AND paused = 1`, week)
	if err != nil {
		return nil, errors.Wrap(err, "which repositories are paused was not read")
	}
	defer rows.Close()
	paused := map[string]bool{}
	for rows.Next() {
		var repo string
		if err := rows.Scan(&repo); err != nil {
			return nil, errors.Wrap(err, "a paused repository did not read")
		}
		paused[repo] = true
	}
	return paused, errors.Wrap(rows.Err(), "not every paused repository was read")
}

// "cant we know it because claude code tels us directly ?"
// 「[Fable 5.2] usageClaudeNow is each week as Claude Code last said it, in the namespace the caller stands in. What」
// 「[Fable 5.2] an hour added is how far it rose in it; a fall is the week beginning again, and adds nothing.」
func usageClaudeNow(store ats.AttestationStore, now time.Time) ([]usageWindow, error) {
	day := now.Add(-usageHoursDrawn * time.Hour)
	names := []string{}
	for _, one := range usageClaude {
		names = append(names, one.window)
	}
	found, err := store.GetAttestations(ats.AttestationFilter{Subjects: names, Predicates: []string{ReadingPredicate}, Actors: []string{ReadingActor},
		TimeStart: types.BoundAt(now.Add(-2 * usageHoursDrawn * time.Hour)), TimeEnd: types.Unbounded(), Limit: ats.EveryRow})
	if err != nil {
		return nil, errors.Wrap(err, "what Claude Code said of its week was not read")
	}
	slices.SortStableFunc(found, func(a, b *types.As) int { return a.Timestamp.Compare(b.Timestamp) })
	windows := []usageWindow{}
	for _, one := range usageClaude {
		window, read, before := usageWindow{Name: one.name}, false, 0.0
		for _, as := range found {
			if len(as.Subjects) == 0 || as.Subjects[0] != one.window || len(as.Predicates) == 0 || as.Predicates[0] != ReadingPredicate {
				continue
			}
			used, says := as.Attributes["used_percentage"].(float64)
			if !says {
				continue
			}
			if rose := used - before; read && rose > 0 && !as.Timestamp.Before(day) {
				window.PerDay += rose
				if hour := hourOf(as.Timestamp, now); hour >= 0 {
					window.Hours[hour] += rose
				}
			}
			read, before = true, used
			window.Used, window.ReadAt = used, as.Timestamp.UTC().Format(time.RFC3339)
			if resets, says := as.Attributes["resets_at"].(float64); says {
				window.Until = time.Unix(int64(resets), 0).UTC().Format(time.RFC3339)
			}
		}
		if read {
			windows = append(windows, window)
		}
	}
	return windows, nil
}

const (
	usageWeekLong = 7 * 24 * time.Hour
	// 「[Opus 5.6] A baseline is of the last usageWeeksBefore weeks that were read, looked for usageWeeksBack weeks back.」
	usageWeeksBefore = 4
	usageWeeksBack   = 12
	// 「[Opus 5.6] usageWeekEnds is how near its end a week was last read to say what it used: a read walks every row in」
	// 「[Opus 5.6] its span, and a week read on its first day alone says nothing of the week.」
	usageWeekEnds = 48 * time.Hour
	// 「[Opus 5.6] usageBeforeKept is how long a baseline stands: a week that is over changes only by a row that lands late.」
	usageBeforeKept = time.Hour
)

// 「[Opus 5.6] usageBefore is what a day of the weeks before used, by the store and the end of the present week.」
type usageBefore struct {
	mu   sync.Mutex
	kept map[usageBeforeOf]usageBeforeSaid
}

type usageBeforeOf struct {
	store  ats.AttestationStore
	window string
}

type usageBeforeSaid struct {
	until  string
	at     time.Time
	perDay *float64
}

// 「[Opus 5.6] into says the baseline of each week.」
func (b *usageBefore) into(store ats.AttestationStore, windows []usageWindow, now time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range windows {
		window := ""
		for _, one := range usageClaude {
			if one.name == windows[i].Name {
				window = one.window
			}
		}
		of := usageBeforeOf{store, window}
		said, known := b.kept[of]
		if !known || said.until != windows[i].Until || now.Sub(said.at) >= usageBeforeKept {
			perDay, err := usageDayBefore(store, window, windows[i].Until)
			if err != nil {
				return err
			}
			said = usageBeforeSaid{until: windows[i].Until, at: now, perDay: perDay}
			if b.kept == nil {
				b.kept = map[usageBeforeOf]usageBeforeSaid{}
			}
			b.kept[of] = said
		}
		windows[i].Baseline = said.perDay
	}
	return nil
}

// 「[Opus 5.6] usageDayBefore is what a day used in the weeks before the one that ends at until: each as it was last」
// 「[Opus 5.6] read, over the days it had run by then. nil is that none was read near its end.」
func usageDayBefore(store ats.AttestationStore, window, until string) (*float64, error) {
	if until == "" {
		return nil, nil
	}
	ends, err := time.Parse(time.RFC3339, until)
	if err != nil {
		return nil, errors.Wrapf(err, "the week of %s ends at %q, which is no time", window, until)
	}
	total, weeks := 0.0, 0
	for back := 1; back <= usageWeeksBack && weeks < usageWeeksBefore; back++ {
		end := ends.Add(-time.Duration(back) * usageWeekLong)
		near := end.Add(-usageWeekEnds)
		found, err := store.GetAttestations(ats.AttestationFilter{Subjects: []string{window}, Predicates: []string{ReadingPredicate}, Actors: []string{ReadingActor},
			TimeStart: types.BoundAt(near), TimeEnd: types.BoundAt(end), Limit: ats.EveryRow})
		if err != nil {
			return nil, errors.Wrapf(err, "the week of %s that ended %s was not read", window, end.Format(time.DateOnly))
		}
		var last time.Time
		used := 0.0
		for _, as := range found {
			if len(as.Subjects) == 0 || as.Subjects[0] != window || len(as.Predicates) == 0 || as.Predicates[0] != ReadingPredicate ||
				as.Timestamp.Before(near) || !as.Timestamp.Before(end) || !as.Timestamp.After(last) {
				continue
			}
			if says, ok := as.Attributes["used_percentage"].(float64); ok {
				last, used = as.Timestamp, says
			}
		}
		if last.IsZero() {
			continue
		}
		total += used / (last.Sub(end.Add(-usageWeekLong)).Hours() / 24)
		weeks++
	}
	if weeks == 0 {
		return nil, nil
	}
	day := total / float64(weeks)
	return &day, nil
}

// 「[Fable 5.2] Handle is what GitHub bills and what Claude Code says: GET. One that did not read says why, and」
// 「[Fable 5.2] the other stands. No line names these paths, so ROOT alone reaches them.」
func (s *Usage) Handle(w http.ResponseWriter, r *http.Request) {
	if !s.node.Method(w, r, http.MethodGet) {
		return
	}
	now := s.usageTime()
	github, err := s.usageGitHubNow(r.Context(), now)
	if err != nil {
		s.logger.Named("usage").Errorw("What GitHub bills was not read for the Usage element", "error", err)
		github.Why = err.Error()
	}
	claude := usageClaudeSaid{Windows: []usageWindow{}}
	store, err := s.node.StoreFor(r)
	if err == nil {
		claude.Windows, err = usageClaudeNow(store, now)
	}
	if err != nil {
		s.logger.Named("usage").Errorw("What Claude Code says of its week was not read for the Usage element", "error", err)
		claude = usageClaudeSaid{Windows: []usageWindow{}, Why: err.Error()}
	} else if err = s.before.into(store, claude.Windows, now); err != nil {
		s.logger.Named("usage").Errorw("What Claude Code used in the weeks before was not read for the Usage element", "error", err)
		claude.Why = err.Error()
	}
	if claude.Logins, err = s.node.Logins(now); err != nil {
		s.logger.Named("usage").Errorw("The logins to Claude were not read for the Usage element", "error", err)
		claude.Logins, claude.LoginsWhy = []any{}, err.Error()
	}
	said := map[string]any{"now": now.UTC().Format(time.RFC3339), "github": github, "claude": claude, "clouds": s.cloudsNow(r.Context(), now)}
	if cloudflare := s.cloudflareNow(); cloudflare != nil {
		said["cloudflare"] = cloudflare
	}
	s.answer(w, said)
}

// 「[Fable 5.2] usageProject is one Sentry project: its day as Sentry Day read it, and its last hours.」
type usageProject struct {
	SentryDay
	Hours [usageHoursDrawn]int `json:"hours"`
	Why   string               `json:"why,omitempty"`
}

// 「[Opus 5.6] usageQuota is one quota at Sentry as it is answered: whose it is, and why it was not read.」
type usageQuota struct {
	Name string `json:"name"`
	SentryQuota
	Until string `json:"until"`
	Why   string `json:"why,omitempty"`
}

// 「[Opus 5.6] quotas is every quota at Sentry. took, of and why beside it are its errors, for an element that reads no quotas.」
// 「[Fable 5.2] HandleSentry is what Sentry took: of the quota since the 11th, and each project with a cap, its」
// 「[Fable 5.2] day and its last hours. GET. Each is asked at once, as Sentry answers one in a second or more.」
func (s *Usage) HandleSentry(w http.ResponseWriter, r *http.Request) {
	if !s.node.Method(w, r, http.MethodGet) {
		return
	}
	now, ctx := time.Now(), r.Context()
	_, whole := s.node.Sentry.Period(now)
	until := whole.Format(time.RFC3339)
	var waits sync.WaitGroup
	each := func(name string, do func()) {
		waits.Add(1)
		sacred.Go(name, func() {
			defer waits.Done()
			do()
		})
	}
	quotas := []usageQuota{{Name: SentryErrors, Until: until}, {Name: SentrySpans, Until: until}}
	for i := range quotas {
		one := &quotas[i]
		each("a quota at Sentry, for the Usage element", func() {
			var err error
			if one.SentryQuota, err = s.node.Sentry.All(ctx, one.Name, now); err != nil {
				s.logger.Named("usage").Errorw("A quota at Sentry was not read for the Usage element", "of", one.Name, "error", err)
				one.Why = err.Error()
			}
		})
	}
	projects := []usageProject{}
	for _, project := range s.node.Sentry.Capped() {
		projects = append(projects, usageProject{SentryDay: SentryDay{Project: project}})
	}
	slices.SortFunc(projects, func(a, b usageProject) int { return strings.Compare(a.Project, b.Project) })
	for i := range projects {
		one := &projects[i]
		each("what Sentry took of a project, for the Usage element", func() {
			project := one.Project
			today, err := s.node.Sentry.Day(ctx, project, now)
			if err != nil {
				one.Why = err.Error()
				return
			}
			one.SentryDay = today
			if one.Hours, err = s.node.Sentry.Hours(ctx, project, now); err != nil {
				one.Why = err.Error()
			}
		})
	}
	waits.Wait()
	s.answer(w, map[string]any{"now": now.UTC().Format(time.RFC3339), "quotas": quotas,
		"took": quotas[0].Took, "of": quotas[0].Of, "until": until, "why": quotas[0].Why,
		"raised_by": s.node.Sentry.RaisedBy(), "projects": projects})
}

// 「[Fable 5.2] usageRefused answers a press that says nothing that can be done.」
func (s *Usage) usageRefused(w http.ResponseWriter, title string, why any) {
	s.node.Whole(w, http.StatusBadRequest, layer.Make(errors.What{
		Severity: errors.Warn, Context: errors.Context{Surface: "usage", Region: "github"}, Title: title, Why: fmt.Sprint(why),
	}))
}

// 「[Fable 5.2] usagePressed holds each repository to its ceiling as it stands after a press, and answers what the」
// 「[Fable 5.2] element reads. What was not switched is said on the repository, and tried again at the next reading.」
func (s *Usage) usagePressed(w http.ResponseWriter, ctx context.Context, gh Asker) {
	notSettled := s.settleUsage(ctx, gh, s.usageTime())
	if notSettled != nil {
		s.logger.Named("usage").Errorw("A repository is not held as its ceiling says after a press", "error", notSettled)
	}
	said, err := s.usageGitHubNow(ctx, s.usageTime())
	if err != nil {
		s.node.Failed(w, err, governance.Say("the-press-was-kept-and-what-stands"), http.StatusInternalServerError)
		return
	}
	onARepo := slices.ContainsFunc(said.Owners, func(owner usageOwner) bool {
		return slices.ContainsFunc(owner.Repos, func(one usageRepo) bool { return one.NotDone != "" })
	})
	if notSettled != nil && !onARepo {
		said.Why = "The press is kept, and GitHub is not yet switched as it says: " + notSettled.Error()
	}
	s.answer(w, said)
}

// "and when i press +0.50, that project limit for that week becomes 3.50"
// "when you press pause, it stays yellow until its limit reset."
// "i want the pause to be there as well, and just like the sentry one, i want to be able to edit the 3.00"
// 「[Fable 5.2] HandleRepo is the presses of a repository: POST {"repo": "owner/name", "give": true} gives it 50」
// 「[Fable 5.2] cents more this week, {"paused": true} stops it until Monday or resumed, {"each": 4.00} is its own ceiling.」
func (s *Usage) HandleRepo(w http.ResponseWriter, r *http.Request) {
	if !s.node.Method(w, r, http.MethodPost) {
		return
	}
	var asked struct {
		Repo   string   `json:"repo"`
		Give   bool     `json:"give"`
		Paused *bool    `json:"paused"`
		Each   *float64 `json:"each"`
	}
	err := json.NewDecoder(r.Body).Decode(&asked)
	says := 0
	for _, one := range []bool{asked.Give, asked.Paused != nil, asked.Each != nil} {
		if one {
			says++
		}
	}
	if err != nil || says != 1 {
		s.usageRefused(w, governance.Say("a-press-on-a-repository-says-one"), err)
		return
	}
	press := repoPress{paused: asked.Paused}
	if asked.Each != nil {
		if press.cents = usageCents(*asked.Each); press.cents == 0 {
			s.usageRefused(w, usageNoCeiling, *asked.Each)
			return
		}
	}
	gh, asks := s.usageGitHub()
	if !asks {
		s.usageRefused(w, governance.Say("this-node-does-not-sign-as-the"), governance.Say("press-it-on-the-node-that-does"))
		return
	}
	// 「[Fable 5.2] A press that reached the node is carried through, waited for or not.」
	ctx := context.WithoutCancel(r.Context())
	if s.keepRepoPress(w, ctx, asked.Repo, press) {
		s.usagePressed(w, ctx, gh)
	}
}

// 「[Fable 5.2] repoPress is one press on a repository: its own ceiling in cents, paused or not, or else given more.」
type repoPress struct {
	cents  int
	paused *bool
}

const usageNoCeiling = "A ceiling is from $0.01 to $1000.00 a week"

// 「[Fable 5.2] usageCents is a ceiling said in dollars, or 0 where it is none.」
func usageCents(dollars float64) int {
	if cents := math.Round(dollars * 100); cents >= 1 && cents <= usageMostCents {
		return int(cents)
	}
	return 0
}

// 「[Fable 5.2] keepRepoPress writes a press on a repository down, as it stands at that moment: no reading settles it」
// 「[Fable 5.2] in between. False is a press not kept, and answered so.」
func (s *Usage) keepRepoPress(w http.ResponseWriter, ctx context.Context, repo string, press repoPress) bool {
	s.bills.settling.Lock()
	defer s.bills.settling.Unlock()
	now := s.usageTime()
	stands, err := s.usageGitHubNow(ctx, now)
	if err != nil {
		s.node.Failed(w, err, governance.Say("what-is-billed-was-not-read-so", "repo", repo), http.StatusInternalServerError)
		return false
	}
	known := slices.ContainsFunc(stands.Owners, func(owner usageOwner) bool {
		return slices.ContainsFunc(owner.Repos, func(one usageRepo) bool { return one.Repo == repo })
	})
	if !known {
		s.usageRefused(w, governance.Say("github-bills-no-such-repository"), repo)
		return false
	}
	monday, _ := usageWeek(now)
	week := monday.Format(time.DateOnly)
	switch {
	case press.cents > 0:
		if _, err := s.nodeDB.ExecContext(ctx, `INSERT INTO usage_limits (name, cents, at) VALUES (?, ?, ?)
			ON CONFLICT (name) DO UPDATE SET cents = excluded.cents, at = excluded.at`, repo, press.cents, now.UTC().Format(time.RFC3339)); err != nil {
			s.node.Failed(w, err, governance.Say("the-ceiling-of-was-not-kept", "repo", repo), http.StatusInternalServerError)
			return false
		}
		s.logger.Named("usage").Infow("The ceiling of a repository was said", "repo", repo, "cents", press.cents)
	case press.paused == nil:
		if err := s.giveRepo(ctx, repo, week); err != nil {
			s.node.Failed(w, err, governance.Say("nothing-was-given", "repo", repo), http.StatusInternalServerError)
			return false
		}
		s.logger.Named("usage").Infow("A repository was given more this week", "repo", repo, "cents", usageGives, "week", week)
	default:
		if _, err := s.nodeDB.ExecContext(ctx, `INSERT INTO usage_hits (repo, week, at, paused) VALUES (?, ?, ?, ?)
			ON CONFLICT (repo, week) DO UPDATE SET paused = excluded.paused`, repo, week, now.UTC().Format(time.RFC3339), *press.paused); err != nil {
			s.node.Failed(w, err, governance.Say("that-is-paused-or-resumed-was-not", "repo", repo), http.StatusInternalServerError)
			return false
		}
		s.logger.Named("usage").Infow("A repository was paused or resumed", "repo", repo, "paused", *press.paused, "week", week)
	}
	return true
}

// 「[Fable 5.2] giveRepo gives a repository usageGives more this week, and no longer paused: both, or neither.」
func (s *Usage) giveRepo(ctx context.Context, repo, week string) error {
	tx, err := s.nodeDB.BeginTx(ctx, nil)
	if err != nil {
		return errors.Wrap(err, "the node's store took no press")
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO usage_given (repo, week, cents) VALUES (?, ?, ?)
		ON CONFLICT (repo, week) DO UPDATE SET cents = usage_given.cents + excluded.cents`, repo, week, usageGives); err != nil {
		return errors.Wrapf(err, "what was given %s was not kept", repo)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE usage_hits SET paused = 0 WHERE repo = ? AND week = ?`, repo, week); err != nil {
		return errors.Wrapf(err, "that %s is no longer paused was not kept", repo)
	}
	return errors.Wrapf(tx.Commit(), "what was given %s was not kept", repo)
}

// 「[Fable 5.2] HandleLimit says what every repository may be billed a week, from now on: POST {"each": 3.00}.」
// 「[Opus 5.5] Or what an organization's Actions may be billed a month, GitHub's own budget: POST {"owner": "abcd-nl", "max": 25}.」
func (s *Usage) HandleLimit(w http.ResponseWriter, r *http.Request) {
	if !s.node.Method(w, r, http.MethodPost) {
		return
	}
	var asked struct {
		Each  *float64 `json:"each"`
		Owner string   `json:"owner"`
		Max   *float64 `json:"max"`
	}
	if err := json.NewDecoder(r.Body).Decode(&asked); err != nil || (asked.Each == nil) == (asked.Max == nil) {
		s.usageRefused(w, governance.Say("a-limit-names-dollars-a-week-for"), err)
		return
	}
	if asked.Max != nil {
		s.usageMonthMax(w, r, asked.Owner, *asked.Max)
		return
	}
	cents := usageCents(*asked.Each)
	if cents == 0 {
		s.usageRefused(w, usageNoCeiling, *asked.Each)
		return
	}
	gh, asks := s.usageGitHub()
	if !asks {
		s.usageRefused(w, governance.Say("this-node-does-not-sign-as-the"), governance.Say("say-it-on-the-node-that-does"))
		return
	}
	ctx := context.WithoutCancel(r.Context())
	if _, err := s.nodeDB.ExecContext(ctx, `INSERT INTO usage_limits (name, cents, at) VALUES (?, ?, ?)
		ON CONFLICT (name) DO UPDATE SET cents = excluded.cents, at = excluded.at`, usageEach, cents, time.Now().UTC().Format(time.RFC3339)); err != nil {
		s.node.Failed(w, err, governance.Say("the-ceiling-of-each-repository-was-not"), http.StatusInternalServerError)
		return
	}
	s.logger.Named("usage").Infow("The ceiling of each repository was said", "cents", cents)
	s.usagePressed(w, ctx, gh)
}

// 「[Opus 5.5] usageMonthMaxMost is the most a month's max is said at, in dollars.」
const usageMonthMaxMost = 100000

// 「[Opus 5.5] usageMonthMax says an organization's Actions budget on GitHub, which keeps it in whole dollars.」
func (s *Usage) usageMonthMax(w http.ResponseWriter, r *http.Request, owner string, dollars float64) {
	if dollars != math.Trunc(dollars) || dollars < 1 || dollars > usageMonthMaxMost {
		s.usageRefused(w, governance.Say("github-keeps-a-months-max-in-whole"), dollars)
		return
	}
	gh, asks := s.usageGitHub()
	if !asks {
		s.usageRefused(w, governance.Say("this-node-does-not-sign-as-the-2"), governance.Say("say-it-on-the-node-that-does"))
		return
	}
	ctx := context.WithoutCancel(r.Context())
	if err := s.sayMonthMax(ctx, gh, owner, func(int64) int64 { return int64(dollars) }); err != nil {
		s.node.Whole(w, http.StatusBadGateway, layer.Make(errors.What{
			Severity: errors.Warn, Context: errors.Context{Surface: "usage", Region: "github"}, Title: "The month's max was not changed", Why: err.Error(),
		}))
		return
	}
	s.usagePressed(w, ctx, gh)
}
