package usage

// "the limit needs to be on the project, settable via usage"
// 「[Opus 5.6] A project that sent its day is closed at Google itself: its machines are stopped. A firewall's rule, and a」
// 「[Opus 5.6] network without its route, both let what was already going out go on: seen on G, 2026-12-28. Under its day」
// 「[Opus 5.6] again, raised or at midnight UTC, the machines that were stopped here are started, by the label they got.」

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] Where Google keeps a project's machines, and how long one is waited for to stop or start.」
var (
	googleCompute = "https://compute.googleapis.com"
	netStandsIn   = 30 * time.Second
	netLooksEvery = time.Second
)

// 「[Opus 5.6] netStopped is the label of a machine stopped here. One a person stopped has none, and stays stopped.」
const netStopped = "qntx-usage-stopped"

// 「[Opus 5.6] netMachine is a machine at Google, as it is listed.」
type netMachine struct {
	Name        string            `json:"name"`
	Zone        string            `json:"zone"`
	Status      string            `json:"status"`
	Labels      map[string]string `json:"labels"`
	Fingerprint string            `json:"labelFingerprint"`
}

// 「[Opus 5.6] goes is a machine that is on or coming on; one that is stopping is on its way out and takes no order.」
func (m netMachine) goes() bool {
	return !slices.Contains([]string{"STOPPING", "STOPPED", "TERMINATED", "SUSPENDING", "SUSPENDED"}, m.Status)
}

func (m netMachine) stoppedHere() bool { return m.Labels[netStopped] != "" }

// 「[Opus 5.6] askCompute asks Google one thing of project's machines.」
func (s *Usage) askCompute(ctx context.Context, method, project, of string, asks url.Values, sent, answer any) error {
	if s.node.GoogleToken == nil {
		return errors.New("the node is not connected to Google Cloud")
	}
	token, err := s.node.GoogleToken(ctx)
	if err != nil {
		return errors.Wrap(err, "Google did not let the node in")
	}
	var body io.Reader
	if sent != nil {
		raw, err := json.Marshal(sent)
		if err != nil {
			return errors.Wrapf(err, "what is asked of %s of %s was not written", of, project)
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, googleCompute+"/compute/v1/projects/"+url.PathEscape(project)+"/"+of+"?"+asks.Encode(), body)
	if err != nil {
		return errors.Wrapf(err, "the node could not ask %s of %s", of, project)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	return errors.Wrapf(usageAsk(req, answer), "%s of %s", of, project)
}

// 「[Opus 5.6] netMachines is every machine of project, in every zone.」
func (s *Usage) netMachines(ctx context.Context, project string) ([]netMachine, error) {
	var all []netMachine
	asks := url.Values{}
	for {
		var page struct {
			Zones map[string]struct {
				Machines []netMachine `json:"instances"`
			} `json:"items"`
			Next string `json:"nextPageToken"`
		}
		if err := s.askCompute(ctx, http.MethodGet, project, "aggregated/instances", asks, nil, &page); err != nil {
			return nil, err
		}
		for _, zone := range slices.Sorted(maps.Keys(page.Zones)) {
			all = append(all, page.Zones[zone].Machines...)
		}
		if page.Next == "" {
			return all, nil
		}
		asks.Set("pageToken", page.Next)
	}
}

// 「[Opus 5.6] tellMachine has Google do one thing with a machine.」
func (s *Usage) tellMachine(ctx context.Context, project string, one netMachine, does string, sent any) error {
	zone := one.Zone[strings.LastIndex(one.Zone, "/")+1:]
	var taken struct{}
	return s.askCompute(ctx, http.MethodPost, project, "zones/"+url.PathEscape(zone)+"/instances/"+url.PathEscape(one.Name)+"/"+does, nil, sent, &taken)
}

// 「[Opus 5.6] labelMachine says on a machine at Google that it was stopped here, or takes that away.」
func (s *Usage) labelMachine(ctx context.Context, project string, one netMachine, stopped bool) error {
	labels := maps.Clone(one.Labels)
	if labels == nil {
		labels = map[string]string{}
	}
	if delete(labels, netStopped); stopped {
		labels[netStopped] = "yes"
	}
	return s.tellMachine(ctx, project, one, "setLabels", map[string]any{"labels": labels, "labelFingerprint": one.Fingerprint})
}

// 「[Opus 5.6] closeNet stops every machine of project, or starts those it stopped, and returns once Google says so.」
func (s *Usage) closeNet(ctx context.Context, project string, closed bool) error {
	s.netClosing.Lock()
	defer s.netClosing.Unlock()

	for until := time.Now().Add(netStandsIn); ; {
		machines, err := s.netMachines(ctx, project)
		if err != nil {
			return err
		}
		var waited []string
		for _, one := range machines {
			switch {
			case closed && one.goes():
				waited = append(waited, one.Name+" is "+one.Status)
				if !one.stoppedHere() {
					// 「[Opus 5.6] First the label: a machine stopped without it would not come back.」
					err = s.labelMachine(ctx, project, one, true)
				} else {
					err = s.tellMachine(ctx, project, one, "stop", nil)
				}
			case !closed && one.stoppedHere() && one.goes():
				err = s.labelMachine(ctx, project, one, false)
			case !closed && one.stoppedHere():
				waited = append(waited, one.Name+" is "+one.Status)
				if one.Status == "TERMINATED" || one.Status == "STOPPED" {
					err = s.tellMachine(ctx, project, one, "start", nil)
				}
			}
			if err != nil {
				return errors.Wrapf(err, "%s of %s", one.Name, project)
			}
		}
		if len(waited) == 0 {
			return nil
		}
		if time.Now().After(until) {
			return errors.Newf("Google was asked, and after %s %s", netStandsIn, strings.Join(waited, ", "))
		}
		select {
		case <-ctx.Done():
			return errors.Wrapf(ctx.Err(), "whether %s is closed was not read", project)
		case <-time.After(netLooksEvery):
		}
	}
}

// 「[Opus 5.6] holdNet closes project when it sent its day and opens it when it did not, and keeps which it is, or why it」
// 「[Opus 5.6] is not known.」
func (s *Usage) holdNet(ctx context.Context, project string, now time.Time) error {
	s.netMu.Lock()
	was := s.net[project]
	s.netMu.Unlock()
	if was.ways == nil {
		// 「[Opus 5.6] Not read is not nothing sent: a machine stopped for its day would be started.」
		return errors.Newf("what %s sent is not read yet, and its machines are left as they are: %s", project, was.why)
	}
	net, _, err := s.netNow(ctx, project, now)
	if err != nil {
		return err
	}
	err = s.closeNet(ctx, project, net.Out.Full)
	s.netMu.Lock()
	defer s.netMu.Unlock()
	read := s.net[project]
	if err == nil {
		read.closed, read.notHeld = net.Out.Full, ""
	} else {
		read.notHeld = err.Error()
	}
	s.net[project] = read
	return err
}
