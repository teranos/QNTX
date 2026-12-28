package usage

// "the limit needs to be on the project, settable via usage"
// 「[Opus 5.6] A project that sent its day is closed at Google itself: each of its networks gets a rule, before every」
// 「[Opus 5.6] other, that nothing goes out. Under its day again, raised or at midnight UTC, the rules go. What stands is」
// 「[Opus 5.6] read at Google each time and not remembered here, so a node that was away finds it as it is.」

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

// 「[Opus 5.6] Where Google keeps a project's networks and their rules, and how long one made or taken away is waited for.」
var (
	googleCompute = "https://compute.googleapis.com"
	netStandsIn   = 45 * time.Second
	netLooksEvery = time.Second
)

// 「[Opus 5.6] netRuleOf begins the name of each rule made here, and no other rule is touched.」
const netRuleOf = "qntx-usage-"

// 「[Opus 5.6] netRule is a rule of a network at Google, as it is asked for.」
type netRule struct {
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Network     string       `json:"network"`
	Direction   string       `json:"direction"`
	Priority    int          `json:"priority"`
	Denied      []netRuleAll `json:"denied"`
	To          []string     `json:"destinationRanges"`
}

type netRuleAll struct {
	Protocol string `json:"IPProtocol"`
}

// 「[Opus 5.6] askCompute asks Google of project's of, a list read whole or one thing done.」
func (s *Usage) askCompute(ctx context.Context, method, project, of string, sent any, took func(json.RawMessage) error) error {
	if s.node.GoogleToken == nil {
		return errors.New("the node is not connected to Google Cloud")
	}
	token, err := s.node.GoogleToken(ctx)
	if err != nil {
		return errors.Wrap(err, "Google did not let the node in")
	}
	asks := url.Values{}
	for {
		var body io.Reader
		if sent != nil {
			raw, err := json.Marshal(sent)
			if err != nil {
				return errors.Wrapf(err, "what is asked of %s of %s was not written", of, project)
			}
			body = bytes.NewReader(raw)
		}
		req, err := http.NewRequestWithContext(ctx, method, googleCompute+"/compute/v1/projects/"+url.PathEscape(project)+"/global/"+of+"?"+asks.Encode(), body)
		if err != nil {
			return errors.Wrapf(err, "the node could not ask %s of %s", of, project)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		var page struct {
			Items []json.RawMessage `json:"items"`
			Next  string            `json:"nextPageToken"`
		}
		if err := usageAsk(req, &page); err != nil {
			return errors.Wrapf(err, "%s of %s", of, project)
		}
		for _, item := range page.Items {
			if err := took(item); err != nil {
				return errors.Wrapf(err, "one of %s of %s was not readable", of, project)
			}
		}
		if page.Next == "" {
			return nil
		}
		asks.Set("pageToken", page.Next)
	}
}

// 「[Opus 5.6] netRulesStanding is the name of each rule of ours that stands in project.」
func (s *Usage) netRulesStanding(ctx context.Context, project string) ([]string, error) {
	var standing []string
	err := s.askCompute(ctx, http.MethodGet, project, "firewalls", nil, func(item json.RawMessage) error {
		var one struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(item, &one); err != nil {
			return err
		}
		if strings.HasPrefix(one.Name, netRuleOf) {
			standing = append(standing, one.Name)
		}
		return nil
	})
	slices.Sort(standing)
	return standing, err
}

// 「[Opus 5.6] closeNet makes that nothing goes out of project, or that it does again, and returns once Google says so.」
func (s *Usage) closeNet(ctx context.Context, project string, closed bool) error {
	s.netClosing.Lock()
	defer s.netClosing.Unlock()

	wanted := map[string]netRule{}
	if closed {
		if err := s.askCompute(ctx, http.MethodGet, project, "networks", nil, func(item json.RawMessage) error {
			var network struct {
				ID   string `json:"id"`
				Link string `json:"selfLink"`
			}
			if err := json.Unmarshal(item, &network); err != nil {
				return err
			}
			for version, everywhere := range map[string]string{"v4": "0.0.0.0/0", "v6": "::/0"} {
				name := netRuleOf + network.ID + "-" + version
				wanted[name] = netRule{Name: name, Network: network.Link, Direction: "EGRESS", Priority: 0,
					Denied: []netRuleAll{{Protocol: "all"}}, To: []string{everywhere},
					Description: "QNTX Usage: this project sent its day. Raised there, or the next day, this rule goes."}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	names := slices.Sorted(maps.Keys(wanted))

	standing, err := s.netRulesStanding(ctx, project)
	if err != nil {
		return err
	}
	for _, name := range names {
		if slices.Contains(standing, name) {
			continue
		}
		if err := s.askCompute(ctx, http.MethodPost, project, "firewalls", wanted[name], nil); err != nil {
			return errors.Wrapf(err, "%s was not closed", project)
		}
	}
	for _, name := range standing {
		if slices.Contains(names, name) {
			continue
		}
		if err := s.askCompute(ctx, http.MethodDelete, project, "firewalls/"+name, nil, nil); err != nil {
			return errors.Wrapf(err, "%s was not opened", project)
		}
	}
	for until := time.Now().Add(netStandsIn); !slices.Equal(standing, names); {
		if time.Now().After(until) {
			return errors.Newf("Google took what was asked of %s, and after %s these rules stand: %s", project, netStandsIn, strings.Join(standing, ", "))
		}
		select {
		case <-ctx.Done():
			return errors.Wrapf(ctx.Err(), "whether %s is closed was not read", project)
		case <-time.After(netLooksEvery):
		}
		if standing, err = s.netRulesStanding(ctx, project); err != nil {
			return err
		}
	}
	return nil
}

// 「[Opus 5.6] holdNet closes project when it sent its day and opens it when it did not, and keeps which it is, or why it」
// 「[Opus 5.6] is not known.」
func (s *Usage) holdNet(ctx context.Context, project string, now time.Time) error {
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
