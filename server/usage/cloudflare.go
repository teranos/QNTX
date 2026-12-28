package usage

// "and i wish Cloudflare has a usage section in QNTX Usage, becaseu this isnt working for me"
// 「[Opus 5.6] What the account took of each limit of Cloudflare's free plan, as Cloudflare itself counts it. Its own mail」
// 「[Opus 5.6] comes at 90% of a day. Here a limit says what a whole day takes at the current rate, and ROOT is mailed once」
// 「[Opus 5.6] today no longer fits.」

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	am "github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/internal/secretref"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] Where Cloudflare says what it counted. A var so a test points it at a stand-in.」
var cloudflareGraphQL = "https://api.cloudflare.com/client/v4/graphql"

const (
	cloudflareEvery = 5 * time.Minute
	cloudflareDays  = 7
	// 「[Opus 5.6] cloudflareDown is how long a Worker answered nothing but failures before that is said of it.」
	cloudflareDown = 3 * time.Minute

	cloudflareNoStart = "At the limit no Durable Object starts until the reset at 00:00 UTC."
	cloudflareFails   = "Past the limit Durable Objects may answer with an error until 00:00 UTC."
	cloudflare1027    = "Past the limit Cloudflare answers 1027 in place of a Worker until 00:00 UTC."
)

const cloudflareAsks = `query ($account: string!, $week: Date!, $hours: Time!, $minutes: Time!) {
  viewer { accounts(filter: {accountTag: $account}) {
    rowDays: durableObjectsPeriodicGroups(limit: 1000, filter: {date_geq: $week}) { dimensions { at: date namespaceId } sum { rowsRead rowsWritten duration inboundWebsocketMsgCount } }
    rowHours: durableObjectsPeriodicGroups(limit: 5000, filter: {datetime_geq: $hours}) { dimensions { at: datetimeHour namespaceId } sum { rowsRead rowsWritten duration inboundWebsocketMsgCount } }
    rowLast: durableObjectsPeriodicGroups(limit: 5000, filter: {datetime_geq: $minutes}) { dimensions { at: datetimeFiveMinutes namespaceId } sum { rowsRead rowsWritten duration inboundWebsocketMsgCount } }
    askDays: durableObjectsInvocationsAdaptiveGroups(limit: 1000, filter: {date_geq: $week}) { dimensions { at: date namespaceId scriptName } sum { requests } }
    askHours: durableObjectsInvocationsAdaptiveGroups(limit: 5000, filter: {datetime_geq: $hours}) { dimensions { at: datetimeHour namespaceId scriptName } sum { requests } }
    askLast: durableObjectsInvocationsAdaptiveGroups(limit: 5000, filter: {datetime_geq: $minutes}) { dimensions { at: datetimeFiveMinutes namespaceId scriptName } sum { requests } }
    runDays: workersInvocationsAdaptive(limit: 1000, filter: {date_geq: $week}) { dimensions { at: date scriptName } sum { requests } }
    runHours: workersInvocationsAdaptive(limit: 5000, filter: {datetime_geq: $hours}) { dimensions { at: datetimeHour scriptName } sum { requests } }
    runLast: workersInvocationsAdaptive(limit: 5000, filter: {datetime_geq: $minutes}) { dimensions { at: datetimeMinute scriptName status } sum { requests } }
    stored: durableObjectsSqlStorageGroups(limit: 1000, filter: {date_geq: $week}) { dimensions { at: date namespaceId } max { storedBytes } }
  } }
}`

// 「[Opus 5.6] cloudflareRow is what one Worker, or one namespace of Durable Objects, took in the time that began at At.」
type cloudflareRow struct {
	Of struct {
		At        string `json:"at"`
		Namespace string `json:"namespaceId"`
		Worker    string `json:"scriptName"`
		Status    string `json:"status"`
	} `json:"dimensions"`
	Sum struct {
		RowsRead    float64 `json:"rowsRead"`
		RowsWritten float64 `json:"rowsWritten"`
		Duration    float64 `json:"duration"`
		Messages    float64 `json:"inboundWebsocketMsgCount"`
		Requests    float64 `json:"requests"`
	} `json:"sum"`
	Max struct {
		Stored float64 `json:"storedBytes"`
	} `json:"max"`

	at time.Time
}

// 「[Opus 5.6] cloudflareCounts is what Cloudflare counted, by day, by hour, and in the last hour.」
type cloudflareCounts struct {
	RowDays  []cloudflareRow `json:"rowDays"`
	RowHours []cloudflareRow `json:"rowHours"`
	RowLast  []cloudflareRow `json:"rowLast"`
	AskDays  []cloudflareRow `json:"askDays"`
	AskHours []cloudflareRow `json:"askHours"`
	AskLast  []cloudflareRow `json:"askLast"`
	RunDays  []cloudflareRow `json:"runDays"`
	RunHours []cloudflareRow `json:"runHours"`
	RunLast  []cloudflareRow `json:"runLast"`
	Stored   []cloudflareRow `json:"stored"`
}

type cloudflareBy struct{ days, hours, last []cloudflareRow }

func (c *cloudflareCounts) rows() cloudflareBy { return cloudflareBy{c.RowDays, c.RowHours, c.RowLast} }
func (c *cloudflareCounts) runs() cloudflareBy { return cloudflareBy{c.RunDays, c.RunHours, c.RunLast} }
func (c *cloudflareCounts) asks() cloudflareBy {
	return cloudflareBy{slices.Concat(c.AskDays, c.RowDays), slices.Concat(c.AskHours, c.RowHours), slices.Concat(c.AskLast, c.RowLast)}
}

// 「[Opus 5.6] cloudflareLimits is the free plan's, a day: developers.cloudflare.com/durable-objects/platform/pricing and」
// 「[Opus 5.6] developers.cloudflare.com/workers/platform/limits.」
var cloudflareLimits = []struct {
	name, unit, then string
	of               float64
	from             func(*cloudflareCounts) cloudflareBy
	took             func(cloudflareRow) float64
}{
	{"Rows read", "", cloudflareNoStart, 5_000_000, (*cloudflareCounts).rows, func(r cloudflareRow) float64 { return r.Sum.RowsRead }},
	{"Rows written", "", cloudflareNoStart, 100_000, (*cloudflareCounts).rows, func(r cloudflareRow) float64 { return r.Sum.RowsWritten }},
	{"Duration", "GB-s", cloudflareFails, 13_000, (*cloudflareCounts).rows, func(r cloudflareRow) float64 { return r.Sum.Duration }},
	// 「[Opus 5.6] Twenty messages over a WebSocket are one request.」
	{"DO requests", "", cloudflareFails, 100_000, (*cloudflareCounts).asks, func(r cloudflareRow) float64 { return r.Sum.Requests + r.Sum.Messages/20 }},
	{"Requests", "", cloudflare1027, 100_000, (*cloudflareCounts).runs, func(r cloudflareRow) float64 { return r.Sum.Requests }},
}

// 「[Opus 5.6] cloudflareStores is what the free plan stores in all, in MB: 5 GB.」
const cloudflareStores = 5_000

// 「[Opus 5.6] CloudflareLimit is one limit: what was taken of it since the UTC day began, Rate what a whole day takes as the」
// 「[Opus 5.6] last hour went, and Before the middle one of the seven days before. One without a Rate is a total, and no day.」
type CloudflareLimit struct {
	Name    string             `json:"name"`
	Took    float64            `json:"took"`
	Of      float64            `json:"of"`
	Unit    string             `json:"unit,omitempty"`
	Rate    *float64           `json:"rate,omitempty"`
	Before  *float64           `json:"before,omitempty"`
	Then    string             `json:"then,omitempty"`
	Workers []CloudflareWorker `json:"workers"`
}

type CloudflareWorker struct {
	Name  string                    `json:"name"`
	Took  float64                   `json:"took"`
	Hours *[usageHoursDrawn]float64 `json:"hours,omitempty"`
}

// 「[Opus 5.6] CloudflareDown is a Worker whose every request failed, and since when.」
type CloudflareDown struct {
	Worker string `json:"worker"`
	Since  string `json:"since"`
}

type Cloudflare struct {
	Until  string            `json:"until"`
	Limits []CloudflareLimit `json:"limits"`
	Down   []CloudflareDown  `json:"down,omitempty"`
	Why    string            `json:"why,omitempty"`
}

// 「[Opus 5.6] WatchCloudflare asks Cloudflare at once and then every cloudflareEvery, until the node stops.」
func (s *Usage) WatchCloudflare(of am.UsageConfig) {
	for of.Cloudflare.Account != "" {
		ctx, cancel := context.WithTimeout(s.ctx, time.Minute)
		s.readCloudflare(ctx, of.Cloudflare, s.usageTime())
		cancel()
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(cloudflareEvery):
		}
	}
}

// 「[Opus 5.6] readCloudflare keeps what Cloudflare said, and tells ROOT of a limit today does not fit in. Not read, what it」
// 「[Opus 5.6] said before stands with why, until its day is over.」
func (s *Usage) readCloudflare(ctx context.Context, of am.UsageCloudflareConfig, now time.Time) {
	said, err := askCloudflare(ctx, of, now)
	if err != nil {
		s.logger.Named("usage").Errorw("What Cloudflare counted was not read for the Usage element", "error", err)
	}
	s.cloudsMu.Lock()
	if err != nil {
		until := Began(Day, now).AddDate(0, 0, 1).Format(time.RFC3339)
		if s.cloudflare != nil && s.cloudflare.Until == until {
			said = *s.cloudflare
		} else {
			said = Cloudflare{Until: until, Limits: []CloudflareLimit{}}
		}
		said.Why = err.Error()
	}
	s.cloudflare = &said
	s.cloudsMu.Unlock()
	if err != nil {
		return
	}
	if err := s.tellOfCloudflare(ctx, said, now); err != nil {
		s.logger.Named("usage").Errorw("ROOT was not told of a limit at Cloudflare", "error", err)
	}
}

// 「[Opus 5.6] cloudflareNow is what Cloudflare last said; nil is a node that names no account there.」
func (s *Usage) cloudflareNow() *Cloudflare {
	s.cloudsMu.Lock()
	defer s.cloudsMu.Unlock()
	return s.cloudflare
}

func askCloudflare(ctx context.Context, of am.UsageCloudflareConfig, now time.Time) (Cloudflare, error) {
	token, err := secretref.Resolve(ctx, of.TokenRef)
	if err != nil {
		return Cloudflare{}, errors.Wrap(err, "the token for Cloudflare was not read")
	}
	if token == "" {
		return Cloudflare{}, errors.New("am.toml's [usage.cloudflare] names no token")
	}
	day := Began(Day, now)
	asked, err := json.Marshal(map[string]any{"query": cloudflareAsks, "variables": map[string]string{
		"account": of.Account,
		"week":    day.AddDate(0, 0, -cloudflareDays).Format(time.DateOnly),
		"hours":   now.UTC().Truncate(time.Hour).Add(-(usageHoursDrawn - 1) * time.Hour).Format(time.RFC3339),
		"minutes": cloudflareLastHour(now).Format(time.RFC3339),
	}})
	if err != nil {
		return Cloudflare{}, errors.Wrap(err, "what the node asks Cloudflare did not encode")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cloudflareGraphQL, bytes.NewReader(asked))
	if err != nil {
		return Cloudflare{}, errors.Wrapf(err, "the node could not ask %s", cloudflareGraphQL)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	var answered struct {
		Data struct {
			Viewer struct {
				Accounts []cloudflareCounts `json:"accounts"`
			} `json:"viewer"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := usageAsk(req, &answered); err != nil {
		return Cloudflare{}, errors.Wrap(err, "what Cloudflare counted was not read")
	}
	// 「[Opus 5.6] GraphQL refuses with 200.」
	if len(answered.Errors) > 0 {
		var why []string
		for _, one := range answered.Errors {
			why = append(why, one.Message)
		}
		return Cloudflare{}, errors.Newf("Cloudflare did not say what it counted: %s", strings.Join(why, "; "))
	}
	if len(answered.Data.Viewer.Accounts) != 1 {
		return Cloudflare{}, errors.Newf("Cloudflare says %d accounts by the id %s", len(answered.Data.Viewer.Accounts), of.Account)
	}
	return cloudflareOf(&answered.Data.Viewer.Accounts[0], now)
}

// 「[Opus 5.6] cloudflareLastHour is when the last hour Cloudflare has counted whole began: it counts five minutes at a time.」
func cloudflareLastHour(now time.Time) time.Time {
	return now.UTC().Truncate(5 * time.Minute).Add(-time.Hour)
}

func cloudflareOf(counts *cloudflareCounts, now time.Time) (Cloudflare, error) {
	named := map[string]string{}
	for _, rows := range []*[]cloudflareRow{&counts.RowDays, &counts.RowHours, &counts.RowLast, &counts.AskDays, &counts.AskHours, &counts.AskLast,
		&counts.RunDays, &counts.RunHours, &counts.RunLast, &counts.Stored} {
		for i := range *rows {
			one := &(*rows)[i]
			layout := time.RFC3339
			if len(one.Of.At) == len(time.DateOnly) {
				layout = time.DateOnly
			}
			at, err := time.Parse(layout, one.Of.At)
			if err != nil {
				return Cloudflare{}, errors.Wrapf(err, "Cloudflare counted at %q, which is no time", one.Of.At)
			}
			one.at = at
			if one.Of.Namespace != "" && one.Of.Worker != "" {
				named[one.Of.Namespace] = one.Of.Worker
			}
		}
	}
	// 「[Opus 5.6] A namespace nothing was asked of says no Worker, and is there by its id.」
	worker := func(r cloudflareRow) string {
		if r.Of.Worker != "" {
			return r.Of.Worker
		}
		if name := named[r.Of.Namespace]; name != "" {
			return name
		}
		return r.Of.Namespace
	}
	day, last := Began(Day, now), cloudflareLastHour(now)
	said := Cloudflare{Until: day.AddDate(0, 0, 1).Format(time.RFC3339), Limits: []CloudflareLimit{}, Down: cloudflareDownNow(counts.RunLast, now)}
	for _, limit := range cloudflareLimits {
		from := limit.from(counts)
		one := CloudflareLimit{Name: limit.name, Of: limit.of, Unit: limit.unit, Then: limit.then}
		before := make([]float64, cloudflareDays)
		workers := map[string]*CloudflareWorker{}
		of := func(r cloudflareRow) *CloudflareWorker {
			name := worker(r)
			if workers[name] == nil {
				workers[name] = &CloudflareWorker{Name: name, Hours: &[usageHoursDrawn]float64{}}
			}
			return workers[name]
		}
		for _, r := range from.days {
			back := int(day.Sub(r.at) / (24 * time.Hour))
			switch took := limit.took(r); {
			case took == 0:
			case back == 0:
				one.Took += took
				of(r).Took += took
			case back > 0 && back <= cloudflareDays:
				before[back-1] += took
			}
		}
		for _, r := range from.hours {
			if hour := hourOf(r.at, now); hour >= 0 && limit.took(r) > 0 {
				of(r).Hours[hour] += limit.took(r)
			}
		}
		rate := 0.0
		for _, r := range from.last {
			if !r.at.Before(last) && r.at.Before(last.Add(time.Hour)) {
				rate += limit.took(r) * 24
			}
		}
		slices.Sort(before)
		one.Rate, one.Before = &rate, &before[cloudflareDays/2]
		one.Workers = cloudflareWorkers(workers)
		said.Limits = append(said.Limits, one)
	}
	stored := CloudflareLimit{Name: "Stored", Of: cloudflareStores, Unit: "MB"}
	latest := time.Time{}
	for _, r := range counts.Stored {
		if r.at.After(latest) {
			latest = r.at
		}
	}
	holds := map[string]*CloudflareWorker{}
	for _, r := range counts.Stored {
		if r.at.Equal(latest) {
			mb := r.Max.Stored / 1e6
			stored.Took += mb
			holds[r.Of.Namespace] = &CloudflareWorker{Name: worker(r), Took: mb}
		}
	}
	stored.Workers = cloudflareWorkers(holds)
	said.Limits = append(said.Limits, stored)
	return said, nil
}

// 「[Opus 5.6] cloudflareWorkers is each, the one that took the most first.」
func cloudflareWorkers(by map[string]*CloudflareWorker) []CloudflareWorker {
	workers := make([]CloudflareWorker, 0, len(by))
	for _, one := range by {
		workers = append(workers, *one)
	}
	slices.SortFunc(workers, func(a, b CloudflareWorker) int {
		switch {
		case a.Took > b.Took:
			return -1
		case a.Took < b.Took:
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return workers
}

// 「[Opus 5.6] cloudflareDownNow is each Worker that only failed since its last minute with an answer. On 2026-12-28 Cloudflare」
// 「[Opus 5.6] counted no row from 00:00 UTC, and let no object start until 00:10: every limit was whole, and C was down.」
func cloudflareDownNow(minutes []cloudflareRow, now time.Time) []CloudflareDown {
	answered, failed := map[string]time.Time{}, map[string][]time.Time{}
	for _, r := range minutes {
		if r.Of.Status == "success" {
			if r.at.After(answered[r.Of.Worker]) {
				answered[r.Of.Worker] = r.at
			}
		} else if r.Sum.Requests > 0 && r.Of.Status != "clientDisconnected" && r.Of.Status != "responseStreamDisconnected" {
			failed[r.Of.Worker] = append(failed[r.Of.Worker], r.at)
		}
	}
	var down []CloudflareDown
	for worker, at := range failed {
		at = slices.DeleteFunc(at, func(minute time.Time) bool { return !minute.After(answered[worker]) })
		if len(at) == 0 {
			continue
		}
		since, until := slices.MinFunc(at, time.Time.Compare), slices.MaxFunc(at, time.Time.Compare)
		if until.Sub(since) >= cloudflareDown && now.Sub(until) <= 2*cloudflareEvery {
			down = append(down, CloudflareDown{Worker: worker, Since: since.UTC().Format(time.RFC3339)})
		}
	}
	slices.SortFunc(down, func(a, b CloudflareDown) int { return strings.Compare(a.Worker, b.Worker) })
	return down
}

// 「[Opus 5.6] tellOfCloudflare mails ROOT once a day of each limit today does not fit in at the current rate.」
func (s *Usage) tellOfCloudflare(ctx context.Context, said Cloudflare, now time.Time) error {
	if s.node.Tell == nil {
		return nil
	}
	day := Began(Day, now)
	left := day.AddDate(0, 0, 1).Sub(now)
	for _, one := range said.Limits {
		if one.Rate == nil || one.Took+*one.Rate*left.Hours()/24 < one.Of {
			continue
		}
		var told int
		if err := s.nodeDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_cloudflare_told WHERE name = ? AND day = ?`, one.Name, day.Format(time.DateOnly)).Scan(&told); err != nil {
			return errors.Wrapf(err, "whether ROOT was told of %s today was not read", one.Name)
		}
		if told > 0 {
			continue
		}
		when := "It is used up now."
		if one.Took < one.Of {
			runs := now.Add(time.Duration((one.Of - one.Took) / *one.Rate * float64(24*time.Hour)))
			when = fmt.Sprintf("At this rate it is used up at %s UTC.", runs.UTC().Format("15:04"))
		}
		took := "Nothing says which Worker took it."
		if len(one.Workers) > 0 {
			took = fmt.Sprintf("%s took %.0f of it.", one.Workers[0].Name, one.Workers[0].Took)
		}
		if err := s.node.Tell(ctx, fmt.Sprintf("%s at Cloudflare does not last today", one.Name),
			fmt.Sprintf("%.0f of %.0f since 00:00 UTC. %s A usual day takes %.0f.\n\n%s %s", one.Took, one.Of, when, *one.Before, took, one.Then)); err != nil {
			return err
		}
		if _, err := s.nodeDB.ExecContext(ctx, `INSERT INTO usage_cloudflare_told (name, day, at) VALUES (?, ?, ?)`,
			one.Name, day.Format(time.DateOnly), now.UTC().Format(time.RFC3339)); err != nil {
			return errors.Wrapf(err, "that ROOT was told of %s was not kept", one.Name)
		}
	}
	return nil
}
