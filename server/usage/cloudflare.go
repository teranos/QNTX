package usage

// "and i wish Cloudflare has a usage section in QNTX Usage, becaseu this isnt working for me"
// 「[Opus 5.6] What the account took of each limit of Cloudflare's free plan, as Cloudflare itself counts it. Its own mail」
// 「[Opus 5.6] comes at 90% of a day. Here a limit says what a whole day takes at the current rate, and ROOT is mailed once」
// 「[Opus 5.6] today no longer fits.」

import (
	"bytes"
	"cmp"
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
var cloudflareAPI = "https://api.cloudflare.com/client/v4"

const (
	cloudflareEvery = 5 * time.Minute
	cloudflareDays  = 7
	// 「[Opus 5.6] An object that was quiet for a month is no longer there; cloudflareMost is the limit each part is asked with.」
	cloudflareMonth = 30
	cloudflareMost  = 5000
	// 「[Opus 5.6] cloudflareDown is how long a Worker answered nothing but failures before that is said of it.」
	cloudflareDown = 3 * time.Minute

	cloudflareNoStart = "At the limit no Durable Object starts until the reset at 00:00 UTC."
	cloudflareFails   = "Past the limit Durable Objects may answer with an error until 00:00 UTC."
)

const cloudflareAsks = `query ($account: string!, $month: Date!, $hours: Time!, $minutes: Time!) {
  viewer { accounts(filter: {accountTag: $account}) {
    rowDays: durableObjectsPeriodicGroups(limit: 5000, filter: {date_geq: $month}) { dimensions { at: date namespaceId objectId name } sum { rowsRead rowsWritten duration inboundWebsocketMsgCount } }
    rowHours: durableObjectsPeriodicGroups(limit: 5000, filter: {datetime_geq: $hours}) { dimensions { at: datetimeHour namespaceId objectId name } sum { rowsRead rowsWritten duration inboundWebsocketMsgCount } }
    rowLast: durableObjectsPeriodicGroups(limit: 5000, filter: {datetime_geq: $minutes}) { dimensions { at: datetimeFiveMinutes namespaceId objectId name } sum { rowsRead rowsWritten duration inboundWebsocketMsgCount } }
    askDays: durableObjectsInvocationsAdaptiveGroups(limit: 5000, filter: {date_geq: $month}) { dimensions { at: date namespaceId objectId name scriptName } sum { requests } }
    askHours: durableObjectsInvocationsAdaptiveGroups(limit: 5000, filter: {datetime_geq: $hours}) { dimensions { at: datetimeHour namespaceId objectId name scriptName } sum { requests } }
    askLast: durableObjectsInvocationsAdaptiveGroups(limit: 5000, filter: {datetime_geq: $minutes}) { dimensions { at: datetimeFiveMinutes namespaceId objectId name scriptName } sum { requests } }
    runLast: workersInvocationsAdaptive(limit: 5000, filter: {datetime_geq: $minutes}) { dimensions { at: datetimeMinute scriptName status } sum { requests } }
    stored: durableObjectsSqlStorageGroups(limit: 5000, filter: {date_geq: $month}) { dimensions { at: date namespaceId } max { storedBytes } }
  } }
}`

// 「[Opus 5.6] cloudflareRow is what one Durable Object, or one Worker, took in the time that began at At.」
type cloudflareRow struct {
	Of struct {
		At        string `json:"at"`
		Namespace string `json:"namespaceId"`
		Object    string `json:"objectId"`
		Name      string `json:"name"`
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
	RunLast  []cloudflareRow `json:"runLast"`
	Stored   []cloudflareRow `json:"stored"`
}

type cloudflareBy struct{ days, hours, last []cloudflareRow }

func (c *cloudflareCounts) rows() cloudflareBy { return cloudflareBy{c.RowDays, c.RowHours, c.RowLast} }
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
}

// 「[Opus 5.6] cloudflareStores is what the free plan stores in all, in MB: 5 GB.」
const cloudflareStores = 5_000

// 「[Opus 5.6] CloudflareLimit is one limit, which is the account's: what was taken of it since the UTC day began, Rate what a」
// 「[Opus 5.6] whole day takes as the last hour went, and Before the middle one of the seven days before. One without a Rate」
// 「[Opus 5.6] is a total, and no day.」
type CloudflareLimit struct {
	Name   string   `json:"name"`
	Took   float64  `json:"took"`
	Of     float64  `json:"of"`
	Unit   string   `json:"unit,omitempty"`
	Rate   *float64 `json:"rate,omitempty"`
	Before *float64 `json:"before,omitempty"`
	Then   string   `json:"then,omitempty"`
}

// "i would want to know per object"
// 「[Opus 5.6] CloudflareObject is one Durable Object by the name it has there, and what it took of each limit. Last is its last」
// 「[Opus 5.6] day, where that is not today. What a namespace stores is with its one object; one with more objects is there by itself.」
type CloudflareObject struct {
	Name   string           `json:"name"`
	Last   string           `json:"last,omitempty"`
	Limits []CloudflareTook `json:"limits"`
}

type CloudflareTook struct {
	Name   string                    `json:"name"`
	Took   float64                   `json:"took"`
	Rate   *float64                  `json:"rate,omitempty"`
	Before *float64                  `json:"before,omitempty"`
	Hours  *[usageHoursDrawn]float64 `json:"hours,omitempty"`
}

// 「[Opus 5.6] CloudflareDown is a Worker whose every request failed, and since when.」
type CloudflareDown struct {
	Worker string `json:"worker"`
	Since  string `json:"since"`
}

// "make it make sense"
type Cloudflare struct {
	Name    string             `json:"name"`
	Until   string             `json:"until"`
	Limits  []CloudflareLimit  `json:"limits"`
	Objects []CloudflareObject `json:"objects"`
	Down    []CloudflareDown   `json:"down,omitempty"`
	Why     string             `json:"why,omitempty"`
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
	said, err := s.askCloudflare(ctx, of, now)
	if err != nil {
		s.cloudflareToken = ""
		s.logger.Named("usage").Errorw("What Cloudflare counted was not read for the Usage element", "error", err)
	}
	s.cloudsMu.Lock()
	if err != nil {
		until := Began(Day, now).AddDate(0, 0, 1).Format(time.RFC3339)
		if s.cloudflare != nil && s.cloudflare.Until == until {
			said = *s.cloudflare
		} else {
			said = Cloudflare{Name: of.Account, Until: until, Limits: []CloudflareLimit{}, Objects: []CloudflareObject{}}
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

func (s *Usage) askCloudflare(ctx context.Context, of am.UsageCloudflareConfig, now time.Time) (Cloudflare, error) {
	// "this one costs money ?"
	// 「[Opus 5.6] AWS counts each time a secret is unlocked, so it is once, and again after a read that failed.」
	if s.cloudflareToken == "" {
		token, err := secretref.Resolve(ctx, of.TokenRef)
		if err != nil {
			return Cloudflare{}, errors.Wrap(err, "the token for Cloudflare was not read")
		}
		if token == "" {
			return Cloudflare{}, errors.New("am.toml's [usage.cloudflare] names no token")
		}
		s.cloudflareToken = token
	}
	token := s.cloudflareToken
	day := Began(Day, now)
	asked, err := json.Marshal(map[string]any{"query": cloudflareAsks, "variables": map[string]string{
		"account": of.Account,
		"month":   day.AddDate(0, 0, -cloudflareMonth).Format(time.DateOnly),
		"hours":   now.UTC().Truncate(time.Hour).Add(-(usageHoursDrawn - 1) * time.Hour).Format(time.RFC3339),
		"minutes": cloudflareLastHour(now).Format(time.RFC3339),
	}})
	if err != nil {
		return Cloudflare{}, errors.Wrap(err, "what the node asks Cloudflare did not encode")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cloudflareAPI+"/graphql", bytes.NewReader(asked))
	if err != nil {
		return Cloudflare{}, errors.Wrapf(err, "the node could not ask %s", cloudflareAPI)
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
	said, err := cloudflareOf(&answered.Data.Viewer.Accounts[0], now)
	if err != nil {
		return Cloudflare{}, err
	}
	// 「[Opus 5.6] What was counted stands without the name, by the account's id and with why.」
	if said.Name, err = cloudflareName(ctx, of.Account, token); err != nil {
		said.Name, said.Why = of.Account, err.Error()
	}
	return said, nil
}

// 「[Opus 5.6] cloudflareName is by the list of accounts: a token for Account Analytics alone is refused at /accounts/<id>.」
func cloudflareName(ctx context.Context, account, token string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cloudflareAPI+"/accounts?per_page=50", nil)
	if err != nil {
		return "", errors.Wrapf(err, "the node could not ask %s for the account's name", cloudflareAPI)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	var answered struct {
		Result []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"result"`
	}
	if err := usageAsk(req, &answered); err != nil {
		return "", errors.Wrap(err, "the account's name was not read at Cloudflare")
	}
	for _, one := range answered.Result {
		if one.ID == account && one.Name != "" {
			return one.Name, nil
		}
	}
	return "", errors.New("Cloudflare says no name for the account")
}

// 「[Opus 5.6] cloudflareLastHour is when the last hour Cloudflare has counted whole began: it counts five minutes at a time.」
func cloudflareLastHour(now time.Time) time.Time {
	return now.UTC().Truncate(5 * time.Minute).Add(-time.Hour)
}

// 「[Opus 5.6] cloudflareSum is what one object, or all of them, took of one limit.」
type cloudflareSum struct {
	took, rate float64
	before     [cloudflareDays]float64
	hours      [usageHoursDrawn]float64
}

// 「[Opus 5.6] usual is the middle one of the days before.」
func (c *cloudflareSum) usual() *float64 {
	days := slices.Sorted(slices.Values(c.before[:]))
	return &days[cloudflareDays/2]
}

func cloudflareOf(counts *cloudflareCounts, now time.Time) (Cloudflare, error) {
	things, err := cloudflareThingsOf(counts)
	if err != nil {
		return Cloudflare{}, err
	}
	day, last := Began(Day, now), cloudflareLastHour(now)
	said := Cloudflare{Until: day.AddDate(0, 0, 1).Format(time.RFC3339), Limits: []CloudflareLimit{}, Objects: []CloudflareObject{}, Down: cloudflareDownNow(counts.RunLast, now)}
	share := map[*cloudflareThing]float64{}
	for _, limit := range cloudflareLimits {
		from, all, each := limit.from(counts), &cloudflareSum{}, map[*cloudflareThing]*cloudflareSum{}
		both := func(r cloudflareRow) [2]*cloudflareSum {
			thing := things.of(r)
			if each[thing] == nil {
				each[thing] = &cloudflareSum{}
			}
			return [2]*cloudflareSum{all, each[thing]}
		}
		for _, r := range from.days {
			back := int(day.Sub(r.at) / (24 * time.Hour))
			for _, sum := range both(r) {
				if back == 0 {
					sum.took += limit.took(r)
				} else if back > 0 && back <= cloudflareDays {
					sum.before[back-1] += limit.took(r)
				}
			}
		}
		for _, r := range from.hours {
			if hour := hourOf(r.at, now); hour >= 0 {
				for _, sum := range both(r) {
					sum.hours[hour] += limit.took(r)
				}
			}
		}
		for _, r := range from.last {
			if !r.at.Before(last) && r.at.Before(last.Add(time.Hour)) {
				for _, sum := range both(r) {
					sum.rate += limit.took(r) * 24
				}
			}
		}
		said.Limits = append(said.Limits, CloudflareLimit{Name: limit.name, Took: all.took, Of: limit.of, Unit: limit.unit, Rate: &all.rate, Before: all.usual(), Then: limit.then})
		for thing, sum := range each {
			if sum.took == 0 && sum.rate == 0 && sum.hours == [usageHoursDrawn]float64{} {
				continue
			}
			thing.limits = append(thing.limits, CloudflareTook{Name: limit.name, Took: sum.took, Rate: &sum.rate, Before: sum.usual(), Hours: &sum.hours})
			share[thing] = max(share[thing], sum.took/limit.of, sum.rate/limit.of)
		}
	}
	stored, latest := CloudflareLimit{Name: "Stored", Of: cloudflareStores, Unit: "MB"}, time.Time{}
	for _, r := range counts.Stored {
		if r.at.After(latest) {
			latest = r.at
		}
	}
	for _, r := range counts.Stored {
		if mb := r.Max.Stored / 1e6; r.at.Equal(latest) && mb > 0 {
			stored.Took += mb
			thing := things.of(r)
			thing.limits = append(thing.limits, CloudflareTook{Name: stored.Name, Took: mb})
			share[thing] = max(share[thing], mb/stored.Of)
		}
	}
	said.Limits = append(said.Limits, stored)

	slices.SortFunc(things.all, func(a, b *cloudflareThing) int {
		if by := cmp.Compare(share[b], share[a]); by != 0 {
			return by
		}
		return strings.Compare(a.name, b.name)
	})
	for _, thing := range things.all {
		object := CloudflareObject{Name: thing.name, Limits: thing.limits}
		if object.Limits == nil {
			object.Limits = []CloudflareTook{}
		}
		if thing.last.Before(day) {
			object.Last = thing.last.Format(time.DateOnly)
		}
		said.Objects = append(said.Objects, object)
	}
	return said, nil
}

// 「[Opus 5.6] cloudflareThing is a Durable Object, or a namespace that has more than one and says what they store together.」
type cloudflareThing struct {
	name, worker, namespace string
	last                    time.Time
	limits                  []CloudflareTook
}

type cloudflareThings struct {
	all []*cloudflareThing
	by  map[string]*cloudflareThing
}

func cloudflareKey(r cloudflareRow) string { return r.Of.Namespace + "/" + r.Of.Object + "/" }

// 「[Opus 5.6] of is the object a row is about. A row that names none is with the one object of its namespace.」
func (c *cloudflareThings) of(r cloudflareRow) *cloudflareThing { return c.by[cloudflareKey(r)] }

func cloudflareThingsOf(counts *cloudflareCounts) (*cloudflareThings, error) {
	things := &cloudflareThings{by: map[string]*cloudflareThing{}}
	parts := []*[]cloudflareRow{&counts.AskDays, &counts.AskHours, &counts.AskLast, &counts.RowDays, &counts.RowHours, &counts.RowLast,
		&counts.RunLast, &counts.Stored}
	worker := map[string]string{}
	for _, rows := range parts {
		if len(*rows) >= cloudflareMost {
			return nil, errors.Newf("Cloudflare counted more than the %d rows it is asked for, so what it said is not whole", cloudflareMost)
		}
		for i := range *rows {
			one := &(*rows)[i]
			layout := time.RFC3339
			if len(one.Of.At) == len(time.DateOnly) {
				layout = time.DateOnly
			}
			at, err := time.Parse(layout, one.Of.At)
			if err != nil {
				return nil, errors.Wrapf(err, "Cloudflare counted at %q, which is no time", one.Of.At)
			}
			one.at = at
			if one.Of.Namespace != "" && one.Of.Worker != "" {
				worker[one.Of.Namespace] = one.Of.Worker
			}
		}
	}
	named := map[string]int{}
	for _, rows := range parts {
		for _, r := range *rows {
			if r.Of.Object == "" {
				continue
			}
			key := cloudflareKey(r)
			if things.by[key] == nil {
				one := &cloudflareThing{name: r.Of.Name, worker: worker[r.Of.Namespace], namespace: r.Of.Namespace}
				if one.name == "" {
					one.name = r.Of.Object[:min(8, len(r.Of.Object))]
				}
				named[one.name]++
				things.by[key], things.all = one, append(things.all, one)
			}
			if one := things.by[key]; r.at.After(one.last) {
				one.last = r.at
			}
		}
	}
	// 「[Opus 5.6] Two objects by one name are told apart by their Worker.」
	for _, one := range things.all {
		if named[one.name] > 1 && one.worker != "" {
			one.name = one.worker + " " + one.name
		}
	}
	objects := slices.Clone(things.all)
	for _, r := range counts.Stored {
		key := cloudflareKey(r)
		if things.by[key] == nil {
			var its []*cloudflareThing
			for _, one := range objects {
				if one.namespace == r.Of.Namespace {
					its = append(its, one)
				}
			}
			if len(its) == 1 {
				things.by[key] = its[0]
			} else {
				one := &cloudflareThing{name: cmp.Or(worker[r.Of.Namespace], r.Of.Namespace), namespace: r.Of.Namespace}
				things.by[key], things.all = one, append(things.all, one)
			}
		}
		if one := things.by[key]; !slices.Contains(objects, one) && r.at.After(one.last) {
			one.last = r.at
		}
	}
	return things, nil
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
		var each []string
		for _, object := range said.Objects {
			for _, its := range object.Limits {
				if its.Name == one.Name && its.Took > 0 {
					each = append(each, fmt.Sprintf("%s took %.0f of it.", object.Name, its.Took))
				}
			}
		}
		if err := s.node.Tell(ctx, fmt.Sprintf("%s at Cloudflare does not last today", one.Name),
			fmt.Sprintf("%.0f of %.0f since 00:00 UTC. %s A usual day takes %.0f.\n\n%s\n\n%s", one.Took, one.Of, when, *one.Before, strings.Join(each, " "), one.Then)); err != nil {
			return err
		}
		if _, err := s.nodeDB.ExecContext(ctx, `INSERT INTO usage_cloudflare_told (name, day, at) VALUES (?, ?, ?)`,
			one.Name, day.Format(time.DateOnly), now.UTC().Format(time.RFC3339)); err != nil {
			return errors.Wrapf(err, "that ROOT was told of %s was not kept", one.Name)
		}
	}
	return nil
}
