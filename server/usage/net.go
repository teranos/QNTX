package usage

// "i want that but for Net, Net Egress in this case,"
// "on net out, on the fanout, you would see the different networds so you know immediatly which one is expending"
// 「[Opus 5.6] What goes in and out over the net of a project at Google, a UTC day, as Google itself counts it. Each of its」
// 「[Opus 5.6] networks has what ROOT says is OK a day to go out: raised for today, or said anew. Hit, ROOT is mailed, and」
// 「[Opus 5.6] nothing is stopped. Ingress is shown, and has no limit.」

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	am "github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/internal/governance"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] Where Google says what it counted. A var so a test points it at a stand-in.」
var googleMonitoring = "https://monitoring.googleapis.com"

// 「[Opus 5.6] Where Google says which networks there are, and which machine is in which.」
var googleCompute = "https://compute.googleapis.com"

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

// 「[Opus 5.6] netMinute is what went one way, of one machine, in the minute that ended at.」
type netMinute struct {
	at      time.Time
	bytes   int64
	machine string
}

// 「[Opus 5.6] netRead is what Google last said of a project, each way, and why it said nothing new.」
// 「[Opus 5.6] The network of each machine is by its id at Google, one that is gone with it.」
type netRead struct {
	ways     map[string][]netMinute
	networks []string
	in       map[string]string
	why      string
}

// 「[Opus 5.6] NetWay is one way over the net, in bytes: since the UTC day began, and in each of the last hours.」
type NetWay struct {
	Today int64                  `json:"today"`
	Hours [usageHoursDrawn]int64 `json:"hours"`
}

// 「[Opus 5.6] NetNetwork is what goes out of one network, against what is OK. Cap is that a day, PerDay with what was」
// 「[Opus 5.6] raised today.」
type NetNetwork struct {
	Name string `json:"name"`
	NetWay
	Cap    int64 `json:"cap"`
	PerDay int64 `json:"per_day"`
	Full   bool  `json:"full"`
}

// 「[Opus 5.6] Net is a project's traffic, as the element draws it.」
type Net struct {
	In  NetWay `json:"in"`
	Out NetWay `json:"out"`
	// 「[Opus 5.6] Out by network, what sent most today first. One with no machine in it is there.」
	Networks []NetNetwork `json:"networks"`
	RaisedBy int64        `json:"raised_by"`
	Why      string       `json:"why,omitempty"`
}

// 「[Opus 5.6] WatchNet asks Google at once and then every netEvery, until the node stops.」
func (s *Usage) WatchNet(of am.UsageConfig) {
	for len(of.Google.Net) > 0 {
		ctx, cancel := context.WithTimeout(s.ctx, time.Minute)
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
		var networks []string
		var in map[string]string
		var unnamed error
		if err == nil {
			networks, in, unnamed = s.askNetworks(ctx, project)
		}
		s.netMu.Lock()
		if s.net == nil {
			s.net = map[string]netRead{}
		}
		if s.netMachines == nil {
			s.netMachines = map[string]string{}
		}
		for machine, network := range in {
			s.netMachines[project+"/"+machine] = network
		}
		was := s.net[project]
		read := netRead{ways: ways, networks: networks, in: map[string]string{}}
		for machine, network := range s.netMachines {
			if of, id, _ := strings.Cut(machine, "/"); of == project {
				read.in[id] = network
			}
		}
		if err = cmp.Or(err, unnamed); err != nil {
			read.networks, read.why = was.networks, err.Error()
			if unnamed == nil {
				read.ways = was.ways
			}
		}
		s.net[project] = read
		s.netMu.Unlock()
		if err != nil {
			s.logger.Named("usage").Errorw("What goes over the net was not read for the Usage element", "project", project, "error", err)
			continue
		}
		if err := s.tellOfNet(ctx, project, now); err != nil {
			s.logger.Named("usage").Errorw("ROOT was not told of an egress that hit its day", "project", project, "error", err)
		}
	}
}

// 「[Opus 5.6] askGoogle is what of answers, in full: each page is handed to took, which says the next.」
func (s *Usage) askGoogle(ctx context.Context, of string, asks url.Values, page func() any, took func(any) (string, error)) error {
	if s.node.GoogleToken == nil {
		return errors.New("the node is not connected to Google Cloud")
	}
	token, err := s.node.GoogleToken(ctx)
	if err != nil {
		return errors.Wrap(err, "Google did not let the node in")
	}
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, of+"?"+asks.Encode(), nil)
		if err != nil {
			return errors.Wrapf(err, "the node could not ask %s", of)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		answered := page()
		if err := usageAsk(req, answered); err != nil {
			return err
		}
		next, err := took(answered)
		if err != nil || next == "" {
			return err
		}
		asks.Set("pageToken", next)
	}
}

// 「[Opus 5.6] askNet is each minute of the last hours of project, each way, by machine.」
func (s *Usage) askNet(ctx context.Context, project string, now time.Time) (map[string][]netMinute, error) {
	type said struct {
		Series []struct {
			Resource struct {
				Labels struct {
					Machine string `json:"instance_id"`
				} `json:"labels"`
			} `json:"resource"`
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
	from := now.UTC().Truncate(time.Hour).Add(-(usageHoursDrawn - 1) * time.Hour)
	ways := map[string][]netMinute{}
	for _, way := range []string{netIn, netOut} {
		asks := url.Values{
			"filter":             {`metric.type="compute.googleapis.com/instance/network/` + way + `_bytes_count"`},
			"interval.startTime": {from.Format(time.RFC3339)}, "interval.endTime": {now.UTC().Format(time.RFC3339)},
		}
		err := s.askGoogle(ctx, googleMonitoring+"/v3/projects/"+url.PathEscape(project)+"/timeSeries", asks, func() any { return &said{} }, func(page any) (string, error) {
			for _, series := range page.(*said).Series {
				for _, point := range series.Points {
					many, err := strconv.ParseInt(point.Value.Bytes, 10, 64)
					if err != nil {
						return "", errors.Wrapf(err, "what %s %s by %s is no amount", project, way, point.Interval.End.Format(time.RFC3339))
					}
					ways[way] = append(ways[way], netMinute{at: point.Interval.End, bytes: many, machine: series.Resource.Labels.Machine})
				}
			}
			return page.(*said).Next, nil
		})
		if err != nil {
			return nil, errors.Wrapf(err, "what %s %s was not read", project, way)
		}
	}
	return ways, nil
}

// 「[Opus 5.6] askNetworks is each network of project by name, and the network each machine in it is in, by its id. A」
// 「[Opus 5.6] machine in more than one is counted in its first: Google counts by machine.」
func (s *Usage) askNetworks(ctx context.Context, project string) ([]string, map[string]string, error) {
	type named struct {
		Items []struct {
			Name string `json:"name"`
		} `json:"items"`
		Next string `json:"nextPageToken"`
	}
	type machines struct {
		Items map[string]struct {
			Instances []struct {
				ID         string `json:"id"`
				Interfaces []struct {
					Network string `json:"network"`
				} `json:"networkInterfaces"`
			} `json:"instances"`
		} `json:"items"`
		Next string `json:"nextPageToken"`
	}
	at := googleCompute + "/compute/v1/projects/" + url.PathEscape(project)
	networks, in := []string{}, map[string]string{}
	if err := s.askGoogle(ctx, at+"/global/networks", url.Values{}, func() any { return &named{} }, func(page any) (string, error) {
		for _, one := range page.(*named).Items {
			networks = append(networks, one.Name)
		}
		return page.(*named).Next, nil
	}); err != nil {
		return nil, nil, errors.Wrapf(err, "the networks of %s were not read", project)
	}
	if err := s.askGoogle(ctx, at+"/aggregated/instances", url.Values{}, func() any { return &machines{} }, func(page any) (string, error) {
		for _, zone := range page.(*machines).Items {
			for _, one := range zone.Instances {
				if len(one.Interfaces) > 0 {
					in[one.ID] = path.Base(one.Interfaces[0].Network)
				}
			}
		}
		return page.(*machines).Next, nil
	}); err != nil {
		return nil, nil, errors.Wrapf(err, "which machine of %s is in which network was not read", project)
	}
	return networks, in, nil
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
	net := Net{In: netWay(read.ways[netIn], now), Out: netWay(read.ways[netOut], now), Networks: []NetNetwork{}, RaisedBy: netRaisedBy, Why: read.why}
	by := map[string][]netMinute{}
	for _, name := range read.networks {
		by[name] = nil
	}
	for _, one := range read.ways[netOut] {
		network, known := read.in[one.machine]
		if !known {
			if net.Why == "" {
				net.Why = fmt.Sprintf("machine %s is gone, and its network is not known: what it sent is in Net Out alone", one.machine)
			}
			continue
		}
		by[network] = append(by[network], one)
	}
	for name, minutes := range by {
		one, err := s.networkNow(ctx, project, name, netWay(minutes, now), now)
		if err != nil {
			return net, true, err
		}
		net.Networks = append(net.Networks, one)
	}
	slices.SortFunc(net.Networks, func(a, b NetNetwork) int { return cmp.Or(cmp.Compare(b.Today, a.Today), cmp.Compare(a.Name, b.Name)) })
	return net, true, nil
}

// 「[Opus 5.6] networkNow is what went out of one network, against what ROOT said.」
func (s *Usage) networkNow(ctx context.Context, project, network string, way NetWay, now time.Time) (NetNetwork, error) {
	one := NetNetwork{Name: network, NetWay: way, Cap: netPerDay}
	var said sql.NullInt64
	var raised int64
	if err := s.nodeDB.QueryRowContext(ctx, `SELECT (SELECT per_day FROM usage_network_said WHERE project = ? AND network = ?),
		COALESCE((SELECT bytes FROM usage_network_raised WHERE project = ? AND network = ? AND day = ?), 0)`,
		project, network, project, network, now.UTC().Format(time.DateOnly)).Scan(&said, &raised); err != nil {
		return one, errors.Wrapf(err, "what ROOT said network %s of %s may send a day was not read", network, project)
	}
	if said.Valid {
		one.Cap = said.Int64
	}
	one.PerDay = one.Cap + raised
	one.Full = one.Today >= one.PerDay
	return one, nil
}

// "or we hit it and that is also fine, but would warrant an alert."
// 「[Opus 5.6] tellOfNet mails ROOT once for each amount a network's day hit: raised and hit again, it is said again.」
func (s *Usage) tellOfNet(ctx context.Context, project string, now time.Time) error {
	net, _, err := s.netNow(ctx, project, now)
	if err != nil || s.node.Tell == nil {
		return err
	}
	for _, one := range net.Networks {
		if one.Full {
			err = cmp.Or(err, s.tellOfNetwork(ctx, project, one, now))
		}
	}
	return err
}

func (s *Usage) tellOfNetwork(ctx context.Context, project string, one NetNetwork, now time.Time) error {
	day := now.UTC().Format(time.DateOnly)
	var told int
	if err := s.nodeDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_network_told WHERE project = ? AND network = ? AND day = ? AND per_day >= ?`,
		project, one.Name, day, one.PerDay).Scan(&told); err != nil {
		return errors.Wrapf(err, "whether ROOT was told of network %s of %s today was not read", one.Name, project)
	}
	if told > 0 {
		return nil
	}
	mb := func(bytes int64) string { return fmt.Sprintf("%.0f MB", float64(bytes)/1e6) }
	if err := s.node.Tell(ctx, fmt.Sprintf("network %s of %s sent %s today", one.Name, project, mb(one.Today)),
		fmt.Sprintf("You said %s a day is OK. Nothing is stopped.\n\nIn Usage, under Google, %s in Net Out of %s is where you raise it.", mb(one.PerDay), one.Name, project)); err != nil {
		return err
	}
	_, err := s.nodeDB.ExecContext(ctx, `INSERT INTO usage_network_told (project, network, day, per_day, at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (project, network, day) DO UPDATE SET per_day = excluded.per_day, at = excluded.at`, project, one.Name, day, one.PerDay, now.UTC().Format(time.RFC3339))
	return errors.Wrapf(err, "that ROOT was told of network %s of %s was not kept", one.Name, project)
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

// 「[Opus 5.6] HandleNet is the presses of Net Out: POST {"project": "<id>", "network": "<name>"}, with "more": true for netRaisedBy more today,」
// 「[Opus 5.6] or "per_day": bytes for what is OK a day from now on. No line names this path, so ROOT alone reaches it.」
func (s *Usage) HandleNet(w http.ResponseWriter, r *http.Request) {
	if !s.node.Method(w, r, http.MethodPost) {
		return
	}
	var asked struct {
		Project string `json:"project"`
		Network string `json:"network"`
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
	stands, known, err := s.netNow(ctx, asked.Project, now)
	if err != nil || !known {
		s.usageRefused(w, governance.Say("the-net-of-is-not-read-here", "project", asked.Project), cmp.Or(err, errors.New("am.toml's [usage.google] net does not name it, or it was not read yet")))
		return
	}
	if !slices.ContainsFunc(stands.Networks, func(one NetNetwork) bool { return one.Name == asked.Network }) {
		s.usageRefused(w, governance.Say("the-project-has-no-such-network", "project", asked.Project), errors.Newf("it said %q", asked.Network))
		return
	}
	if err := s.keepNetPress(ctx, asked.Project, asked.Network, asked.PerDay, now); err != nil {
		s.node.Failed(w, err, governance.Say("the-press-on-net-out-was-not", "project", asked.Project), http.StatusInternalServerError)
		return
	}
	net, _, err := s.netNow(ctx, asked.Project, now)
	if err != nil {
		s.node.Failed(w, err, governance.Say("the-press-was-kept-and-what-stands"), http.StatusInternalServerError)
		return
	}
	s.logger.Named("usage").Infow("What a network may send a day was said", "project", asked.Project, "network", asked.Network, "more", asked.More, "per_day", asked.PerDay)
	s.answer(w, net)
}

// 「[Opus 5.6] keepNetPress writes down what is OK a day, or else that today was raised once more. What is said anew」
// 「[Opus 5.6] is what stands today too, so what today was raised by goes with it.」
func (s *Usage) keepNetPress(ctx context.Context, project, network string, perDay *int64, now time.Time) error {
	day := now.UTC().Format(time.DateOnly)
	if perDay == nil {
		_, err := s.nodeDB.ExecContext(ctx, `INSERT INTO usage_network_raised (project, network, day, bytes) VALUES (?, ?, ?, ?)
			ON CONFLICT (project, network, day) DO UPDATE SET bytes = usage_network_raised.bytes + excluded.bytes`, project, network, day, netRaisedBy)
		return errors.Wrapf(err, "what network %s of %s was raised by was not kept", network, project)
	}
	tx, err := s.nodeDB.BeginTx(ctx, nil)
	if err != nil {
		return errors.Wrap(err, "the node's store took no press")
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO usage_network_said (project, network, per_day, at) VALUES (?, ?, ?, ?)
		ON CONFLICT (project, network) DO UPDATE SET per_day = excluded.per_day, at = excluded.at`, project, network, *perDay, now.UTC().Format(time.RFC3339)); err != nil {
		return errors.Wrapf(err, "what network %s of %s may send a day was not kept", network, project)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM usage_network_raised WHERE project = ? AND network = ? AND day = ?`, project, network, day); err != nil {
		return errors.Wrapf(err, "what network %s of %s was raised by was not let go", network, project)
	}
	return errors.Wrapf(tx.Commit(), "what network %s of %s may send a day was not kept", network, project)
}
