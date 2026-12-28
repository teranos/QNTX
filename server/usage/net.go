package usage

// "i want that but for Net, Net Egress in this case,"
// 「[Opus 5.6] What goes in and out over the net of a project at Google, a UTC day, as Google itself counts it. Egress」
// 「[Opus 5.6] has what ROOT says is OK a day: raised for today, or said anew. Hit, the project is closed at Google」
// 「[Opus 5.6] (net_closed.go) and ROOT is mailed. Ingress is shown, and has no limit.」

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	am "github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/internal/governance"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] Where Google says what it counted. A var so a test points it at a stand-in.」
var googleMonitoring = "https://monitoring.googleapis.com"

const (
	// 「[Opus 5.6] NetPath is where the egress of a project is raised for today, or what is OK a day is said.」
	NetPath = "/api/usage/net"
	// 「[Opus 5.6] netEvery is how often Google is asked. It says a minute's traffic within four.」
	netEvery = 5 * time.Minute
	// 「[Opus 5.6] netPerDay is what is OK a day until ROOT says another: Google's free 1 GB a month, over its days.」
	netPerDay = 32_000_000
	// 「[Opus 5.6] netRaisedBy is what one press raises today by.」
	netRaisedBy = 10_000_000
	// 「[Opus 5.6] netMost is the most said at a day: a terabyte is a slip of the hand.」
	netMost = 1_000_000_000_000

	netIn  = "received"
	netOut = "sent"
)

// 「[Opus 5.6] netMinute is what went one way in the minute that ended at.」
type netMinute struct {
	at    time.Time
	bytes int64
}

// 「[Opus 5.6] netRead is what Google last said of a project, each way, and why it said nothing new.」
type netRead struct {
	ways map[string][]netMinute
	why  string
	// 「[Opus 5.6] closed is that its machines are stopped for it, and notHeld why that is not as it should be.」
	closed  bool
	notHeld string
}

// 「[Opus 5.6] NetWay is one way over the net, in bytes: since the UTC day began, and in each of the last hours.」
type NetWay struct {
	Today int64                  `json:"today"`
	Hours [usageHoursDrawn]int64 `json:"hours"`
}

// 「[Opus 5.6] NetOut is what goes out, against what is OK. Cap is that a day, PerDay with what was raised today.」
type NetOut struct {
	NetWay
	Cap    int64 `json:"cap"`
	PerDay int64 `json:"per_day"`
	Full   bool  `json:"full"`
	// 「[Opus 5.6] Closed is that its machines are stopped for it.」
	Closed bool `json:"closed"`
}

// 「[Opus 5.6] Net is a project's traffic, as the element draws it.」
type Net struct {
	In       NetWay `json:"in"`
	Out      NetOut `json:"out"`
	RaisedBy int64  `json:"raised_by"`
	Why      string `json:"why,omitempty"`
}

// 「[Opus 5.6] WatchNet asks Google at once and then every netEvery, until the node stops.」
func (s *Usage) WatchNet(of am.UsageConfig) {
	for len(of.Google.Net) > 0 {
		ctx, cancel := context.WithTimeout(s.ctx, 2*time.Minute)
		s.readNet(ctx, of.Google.Net, s.usageTime())
		cancel()
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(netEvery):
		}
	}
}

// 「[Opus 5.6] readNet keeps what Google says of each project, and tells ROOT of an egress that hit its day.」
func (s *Usage) readNet(ctx context.Context, projects []string, now time.Time) {
	for _, project := range projects {
		ways, err := s.askNet(ctx, project, now)
		s.netMu.Lock()
		if s.net == nil {
			s.net = map[string]netRead{}
		}
		read := s.net[project]
		if read.why = ""; err != nil {
			read.why = err.Error()
		} else {
			read.ways = ways
		}
		s.net[project] = read
		s.netMu.Unlock()
		if err != nil {
			s.logger.Named("usage").Errorw("What goes over the net was not read for the Usage element", "project", project, "error", err)
			continue
		}
		if err := s.holdNet(ctx, project, now); err != nil {
			s.logger.Named("usage").Errorw("A project was not closed, or not opened, at Google", "project", project, "error", err)
		}
		if err := s.tellOfNet(ctx, project, now); err != nil {
			s.logger.Named("usage").Errorw("ROOT was not told of an egress that hit its day", "project", project, "error", err)
		}
	}
}

// 「[Opus 5.6] askNet is each minute of the last hours of project, each way, summed over its machines.」
func (s *Usage) askNet(ctx context.Context, project string, now time.Time) (map[string][]netMinute, error) {
	if s.node.GoogleToken == nil {
		return nil, errors.New("the node is not connected to Google Cloud")
	}
	token, err := s.node.GoogleToken(ctx)
	if err != nil {
		return nil, errors.Wrap(err, "Google did not let the node in")
	}
	from := now.UTC().Truncate(time.Hour).Add(-(usageHoursDrawn - 1) * time.Hour)
	ways := map[string][]netMinute{}
	for _, way := range []string{netIn, netOut} {
		asks := url.Values{
			"filter":             {`metric.type="compute.googleapis.com/instance/network/` + way + `_bytes_count"`},
			"interval.startTime": {from.Format(time.RFC3339)}, "interval.endTime": {now.UTC().Format(time.RFC3339)},
		}
		for {
			var page struct {
				Series []struct {
					Points []struct {
						Interval struct {
							End time.Time `json:"endTime"`
						} `json:"interval"`
						Value struct {
							Bytes string `json:"int64Value"`
						} `json:"value"`
					} `json:"points"`
				} `json:"timeSeries"`
				Next string `json:"nextPageToken"`
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, googleMonitoring+"/v3/projects/"+url.PathEscape(project)+"/timeSeries?"+asks.Encode(), nil)
			if err != nil {
				return nil, errors.Wrapf(err, "the node could not ask what %s %s", project, way)
			}
			req.Header.Set("Authorization", "Bearer "+token)
			if err := usageAsk(req, &page); err != nil {
				return nil, errors.Wrapf(err, "what %s %s was not read", project, way)
			}
			for _, series := range page.Series {
				for _, point := range series.Points {
					many, err := strconv.ParseInt(point.Value.Bytes, 10, 64)
					if err != nil {
						return nil, errors.Wrapf(err, "what %s %s by %s is no amount", project, way, point.Interval.End.Format(time.RFC3339))
					}
					ways[way] = append(ways[way], netMinute{at: point.Interval.End, bytes: many})
				}
			}
			if page.Next == "" {
				break
			}
			asks.Set("pageToken", page.Next)
		}
	}
	return ways, nil
}

// 「[Opus 5.6] netWay is what went one way, by now. A minute is in the hour it began in.」
func netWay(minutes []netMinute, now time.Time) NetWay {
	var way NetWay
	day := now.UTC().Truncate(24 * time.Hour)
	for _, one := range minutes {
		began := one.at.Add(-time.Minute)
		if !began.Before(day) {
			way.Today += one.bytes
		}
		if hour := hourOf(began, now); hour >= 0 {
			way.Hours[hour] += one.bytes
		}
	}
	return way
}

// 「[Opus 5.6] netNow is project's traffic as it was last read, against what ROOT said; false is not read yet.」
func (s *Usage) netNow(ctx context.Context, project string, now time.Time) (Net, bool, error) {
	s.netMu.Lock()
	read, asked := s.net[project]
	s.netMu.Unlock()
	if !asked {
		return Net{}, false, nil
	}
	net := Net{In: netWay(read.ways[netIn], now), Out: NetOut{NetWay: netWay(read.ways[netOut], now), Cap: netPerDay, Closed: read.closed}, RaisedBy: netRaisedBy, Why: cmp.Or(read.notHeld, read.why)}
	var said sql.NullInt64
	var raised int64
	if err := s.nodeDB.QueryRowContext(ctx, `SELECT (SELECT per_day FROM usage_net_said WHERE project = ?),
		COALESCE((SELECT bytes FROM usage_net_raised WHERE project = ? AND day = ?), 0)`,
		project, project, now.UTC().Format(time.DateOnly)).Scan(&said, &raised); err != nil {
		return net, true, errors.Wrapf(err, "what ROOT said %s may send a day was not read", project)
	}
	if said.Valid {
		net.Out.Cap = said.Int64
	}
	net.Out.PerDay = net.Out.Cap + raised
	net.Out.Full = net.Out.Today >= net.Out.PerDay
	return net, true, nil
}

// "or we hit it and that is also fine, but would warrant an alert."
// 「[Opus 5.6] tellOfNet mails ROOT once for each amount a project's day hit: raised and hit again, it is said again.」
func (s *Usage) tellOfNet(ctx context.Context, project string, now time.Time) error {
	net, _, err := s.netNow(ctx, project, now)
	if err != nil || !net.Out.Full || s.node.Tell == nil {
		return err
	}
	day := now.UTC().Format(time.DateOnly)
	var told int
	if err := s.nodeDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_net_told WHERE project = ? AND day = ? AND per_day >= ?`,
		project, day, net.Out.PerDay).Scan(&told); err != nil {
		return errors.Wrapf(err, "whether ROOT was told of %s today was not read", project)
	}
	if told > 0 {
		return nil
	}
	mb := func(bytes int64) string { return fmt.Sprintf("%.0f MB", float64(bytes)/1e6) }
	stands := "Its machines are stopped until you raise it, or until midnight UTC."
	if !net.Out.Closed {
		stands = "It is NOT stopped: " + net.Why
	}
	if err := s.node.Tell(ctx, fmt.Sprintf("%s sent %s today", project, mb(net.Out.Today)),
		fmt.Sprintf("You said %s a day is OK. %s\n\nIn Usage, under Google, Net Out of %s is where you raise it.", mb(net.Out.PerDay), stands, project)); err != nil {
		return err
	}
	_, err = s.nodeDB.ExecContext(ctx, `INSERT INTO usage_net_told (project, day, per_day, at) VALUES (?, ?, ?, ?)
		ON CONFLICT (project, day) DO UPDATE SET per_day = excluded.per_day, at = excluded.at`, project, day, net.Out.PerDay, now.UTC().Format(time.RFC3339))
	return errors.Wrapf(err, "that ROOT was told of %s was not kept", project)
}

// 「[Opus 5.6] netInto puts the traffic of each project that is read beside what it costs. Google reports no cost of a」
// 「[Opus 5.6] project no budget counts, which is then said to be unknown.」
func (s *Usage) netInto(ctx context.Context, google *Cloud, now time.Time) error {
	s.netMu.Lock()
	var names []string
	for project := range s.net {
		names = append(names, project)
	}
	s.netMu.Unlock()
	slices.Sort(names)
	for _, project := range names {
		net, _, err := s.netNow(ctx, project, now)
		if err != nil {
			return err
		}
		at := slices.IndexFunc(google.Projects, func(one CloudProject) bool { return one.Name == project })
		if at < 0 {
			google.Projects = append(google.Projects, CloudProject{Name: project, CostUnknown: true})
			at = len(google.Projects) - 1
		}
		google.Projects[at].Net = &net
	}
	return nil
}

// 「[Opus 5.6] HandleNet is the presses of Net Out: POST {"project": "<id>", "more": true} is netRaisedBy more today,」
// 「[Opus 5.6] {"per_day": bytes} is what is OK a day from now on. No line names this path, so ROOT alone reaches it.」
func (s *Usage) HandleNet(w http.ResponseWriter, r *http.Request) {
	if !s.node.Method(w, r, http.MethodPost) {
		return
	}
	var asked struct {
		Project string `json:"project"`
		More    bool   `json:"more"`
		PerDay  *int64 `json:"per_day"`
	}
	if err := json.NewDecoder(r.Body).Decode(&asked); err != nil || asked.More == (asked.PerDay != nil) {
		s.usageRefused(w, governance.Say("a-press-on-net-out-says-one"), cmp.Or(err, errors.New("it said neither, or both")))
		return
	}
	if asked.PerDay != nil && (*asked.PerDay < 1 || *asked.PerDay > netMost) {
		s.usageRefused(w, governance.Say("what-is-ok-a-day-is-from"), *asked.PerDay)
		return
	}
	now, ctx := s.usageTime(), context.WithoutCancel(r.Context())
	if _, known, err := s.netNow(ctx, asked.Project, now); err != nil || !known {
		s.usageRefused(w, governance.Say("the-net-of-is-not-read-here", "project", asked.Project), cmp.Or(err, errors.New("am.toml's [usage.google] net does not name it, or it was not read yet")))
		return
	}
	err := s.keepNetPress(ctx, asked.Project, asked.PerDay, now)
	if err != nil {
		s.node.Failed(w, err, governance.Say("the-press-on-net-out-was-not", "project", asked.Project), http.StatusInternalServerError)
		return
	}
	if err := s.holdNet(ctx, asked.Project, now); err != nil {
		s.node.Failed(w, err, governance.Say("the-press-was-kept-and-google-does-not", "project", asked.Project), http.StatusBadGateway)
		return
	}
	net, _, err := s.netNow(ctx, asked.Project, now)
	if err != nil {
		s.node.Failed(w, err, governance.Say("the-press-was-kept-and-what-stands"), http.StatusInternalServerError)
		return
	}
	s.logger.Named("usage").Infow("What a project may send a day was said", "project", asked.Project, "per_day", net.Out.PerDay, "cap", net.Out.Cap)
	s.answer(w, net)
}

// 「[Opus 5.6] keepNetPress writes down what is OK a day, or else that today was raised once more. What is said anew」
// 「[Opus 5.6] is what stands today too, so what today was raised by goes with it.」
func (s *Usage) keepNetPress(ctx context.Context, project string, perDay *int64, now time.Time) error {
	day := now.UTC().Format(time.DateOnly)
	if perDay == nil {
		_, err := s.nodeDB.ExecContext(ctx, `INSERT INTO usage_net_raised (project, day, bytes) VALUES (?, ?, ?)
			ON CONFLICT (project, day) DO UPDATE SET bytes = usage_net_raised.bytes + excluded.bytes`, project, day, netRaisedBy)
		return errors.Wrapf(err, "what %s was raised by was not kept", project)
	}
	tx, err := s.nodeDB.BeginTx(ctx, nil)
	if err != nil {
		return errors.Wrap(err, "the node's store took no press")
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO usage_net_said (project, per_day, at) VALUES (?, ?, ?)
		ON CONFLICT (project) DO UPDATE SET per_day = excluded.per_day, at = excluded.at`, project, *perDay, now.UTC().Format(time.RFC3339)); err != nil {
		return errors.Wrapf(err, "what %s may send a day was not kept", project)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM usage_net_raised WHERE project = ? AND day = ?`, project, day); err != nil {
		return errors.Wrapf(err, "what %s was raised by was not let go", project)
	}
	return errors.Wrapf(tx.Commit(), "what %s may send a day was not kept", project)
}
