package server

// "The token doesn't carry a date I can read.
// but we know when it was set, and if its not set again in a year minus 4 days."
//
// "and send an email alert on each day before it, 4 times."
//
// "it's also something you would want to see in Usage in claude section, so you can see how your 1y logins are on
// different namespaces and if action is needed."

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/plugin/grpc/services"
	"github.com/teranos/QNTX/server/auth"
	errors "github.com/teranos/sacred-error"
)

const (
	yearLoginLasts = 365 * 24 * time.Hour
	// 「[Opus 5.6] yearLoginMails is on how many of its last days a login is mailed about, once each.」
	yearLoginMails = 4
	// 「[Opus 5.6] yearLoginsAsked is how often the logins are looked at: a mail that did not go is tried again.」
	yearLoginsAsked   = time.Hour
	yearLoginMailName = "claude-login"
)

// "show the login option there, and who's login it is."
//
// 「[Opus 5.6] yearLogin is the one-year login to Claude of one namespace, as Usage reads it. By is what whoever」
// 「[Opus 5.6] logged in calls themselves, or the route they came in by where they are no User here.」
type yearLogin struct {
	Namespace string `json:"namespace"`
	Ends      string `json:"ends,omitempty"`
	By        string `json:"by,omitempty"`
	Mail      string `json:"mail,omitempty"`
	// 「[Opus 5.6] Act is whether somebody has to log in again: it ends within the days it is mailed about, or ended.」
	Act bool   `json:"act"`
	Why string `json:"why,omitempty"`

	ends time.Time
	by   []string
}

// 「[Opus 5.6] daysLeft is how many days begun are left at now: 1 on the last, 0 or less once it ended.」
func (y yearLogin) daysLeft(now time.Time) int {
	return int(math.Ceil(float64(y.ends.Sub(now)) / float64(24*time.Hour)))
}

// "I would be able to see it for all namespaces in case they need to be logged into and by whom."
//
// 「[Opus 5.6] yearLogins is the login of each namespace in service that holds one, the one that ends first on top.」
// 「[Opus 5.6] A namespace not read says why, and the others stand.」
func (s *QNTXServer) yearLogins(now time.Time) ([]yearLogin, error) {
	logins := []yearLogin{}
	known := s.held.Known()
	if known == nil {
		return logins, nil
	}
	listed, err := known.List()
	if err != nil {
		return nil, errors.Wrap(err, "the namespaces were not listed, so their logins to Claude are not known")
	}
	for _, one := range listed {
		if one.Name == auth.NamespaceSystem || (one.Definition != nil && !one.Definition.Enabled) {
			continue
		}
		login, has, err := s.yearLoginIn(one.Name)
		if err != nil {
			login, has = yearLogin{Namespace: one.Name, Why: err.Error()}, true
		}
		if !has {
			continue
		}
		if !login.ends.IsZero() {
			login.Ends, login.Act = login.ends.UTC().Format(time.RFC3339), login.daysLeft(now) <= yearLoginMails
			if login.By, login.Mail, err = s.calledWhoLoggedIn(login); err != nil {
				login.Why = "who logged in was not read: " + err.Error()
			}
		}
		logins = append(logins, login)
	}
	slices.SortFunc(logins, func(a, b yearLogin) int {
		if a.ends.IsZero() != b.ends.IsZero() {
			if a.ends.IsZero() {
				return 1
			}
			return -1
		}
		if at := a.ends.Compare(b.ends); at != 0 {
			return at
		}
		return strings.Compare(a.Namespace, b.Namespace)
	})
	return logins, nil
}

// 「[Opus 5.6] yearLoginIn is the login the namespace holds: a year from when its key was set. False is none.」
func (s *QNTXServer) yearLoginIn(namespace string) (yearLogin, bool, error) {
	newest, err := s.newestKeys(namespace)
	if err != nil {
		return yearLogin{}, false, err
	}
	if as, set := newest[claudeKeyName]; set {
		if _, holds := as.Attributes[keySealed].(string); holds {
			return yearLogin{Namespace: namespace, ends: as.Timestamp.Add(yearLoginLasts), by: as.Actors}, true, nil
		}
	}
	return yearLogin{}, false, nil
}

// 「[Opus 5.6] keepYearLogins mails about the logins that end, every yearLoginsAsked while the node runs.」
func (s *QNTXServer) keepYearLogins() {
	s.wg.Go("claude.logins", func() {
		ticker := time.NewTicker(yearLoginsAsked)
		defer ticker.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case now := <-ticker.C:
				if err := s.mailYearLogins(s.ctx, now); err != nil {
					s.logger.Named("claude").Errorw("Not everybody whose login to Claude ends was mailed", "error", err)
				}
			}
		}
	})
}

// 「[Opus 5.6] mailYearLogins mails about each login in its last yearLoginMails days, once for each of them. Logged in」
// 「[Opus 5.6] again, it ends a year later and is mailed about no more.」
func (s *QNTXServer) mailYearLogins(ctx context.Context, now time.Time) error {
	logins, err := s.yearLogins(now)
	if err != nil {
		return err
	}
	var failed error
	for _, login := range logins {
		if login.Why != "" {
			failed = errors.WithSecondaryError(errors.Newf("the login of %s was not read: %s", login.Namespace, login.Why), failed)
			continue
		}
		if days := login.daysLeft(now); login.ends.IsZero() || days < 1 || days > yearLoginMails {
			continue
		}
		if err := s.mailYearLogin(ctx, login, now); err != nil {
			failed = errors.WithSecondaryError(errors.Wrapf(err, "the login of %s ends, and the mail of it did not go", login.Namespace), failed)
		}
	}
	return failed
}

func (s *QNTXServer) mailYearLogin(ctx context.Context, login yearLogin, now time.Time) error {
	to, err := s.whoLoggedIn(login)
	if err != nil {
		return err
	}
	mail := yearLoginMail(login, to, now)
	told, err := s.mailedBefore(to.ID, mail)
	if err != nil || told {
		return err
	}
	_, _, err = s.nodeMailer.SendAsNode(ctx, to.ID, mail)
	return err
}

// 「[Opus 5.6] whoLoggedIn is the User whose subscription the login is on, and ROOT where that is no User here.」
func (s *QNTXServer) whoLoggedIn(login yearLogin) (auth.User, error) {
	users, err := s.authHandler.Users()
	if err != nil {
		return auth.User{}, err
	}
	for _, user := range users {
		if slices.ContainsFunc(login.by, user.Reaches) && !user.SwitchedOff() && user.PrimaryEmail() != "" {
			return user, nil
		}
	}
	root, found, err := s.authHandler.RootUser()
	if err == nil && !found {
		err = errors.New("nobody has claimed this node, so there is no ROOT User to mail")
	}
	return root, err
}

// "i want to see the name of the user and its email"
//
// 「[Opus 5.6] calledWhoLoggedIn is the name and the mail address of whoever logged in. Of somebody who is no User」
// 「[Opus 5.6] here there is only the route they came in by.」
func (s *QNTXServer) calledWhoLoggedIn(login yearLogin) (name, mail string, err error) {
	users, err := s.authHandler.Users()
	if err != nil {
		return "", "", err
	}
	for _, user := range users {
		if slices.ContainsFunc(login.by, user.Reaches) && (user.DisplayName != "" || user.PrimaryEmail() != "") {
			return user.DisplayName, user.PrimaryEmail(), nil
		}
	}
	return strings.Join(login.by, ", "), "", nil
}

// 「[Opus 5.6] mailedBefore is whether the mail went to the User already, as the node keeps what it mailed: its」
// 「[Opus 5.6] subject names the namespace, the day it ends and the days left. A node started again so says none twice.」
func (s *QNTXServer) mailedBefore(user string, mail services.NodeMail) (bool, error) {
	store, err := s.mailRecords()
	if err != nil {
		return false, err
	}
	found, err := store.GetAttestations(ats.AttestationFilter{Predicates: []string{services.PredicateMailSent},
		TimeStart: types.Unbounded(), TimeEnd: types.Unbounded(), Limit: ats.EveryRow})
	if err != nil {
		return false, errors.Wrap(err, "what was mailed before was not read")
	}
	return slices.ContainsFunc(found, func(as *types.As) bool {
		return slices.Contains(as.Predicates, services.PredicateMailSent) && slices.Contains(as.Subjects, user) &&
			attr(as, "template") == mail.Name && attr(as, "subject") == mail.Subject
	}), nil
}

func yearLoginMail(login yearLogin, to auth.User, now time.Time) services.NodeMail {
	// 「[Opus 5.6] Usage is ROOT's alone: anybody else is told the way that is theirs.」
	where := "with agents login, from Claude"
	if to.Level == auth.LevelRoot {
		where = "in Usage, under Claude Code"
	}
	left := fmt.Sprintf("in %d days", login.daysLeft(now))
	if login.daysLeft(now) == 1 {
		left = "within a day"
	}
	ends := login.ends.UTC()
	return services.DrawnNodeMail(yearLoginMailName,
		fmt.Sprintf("%s's Claude login ends %s, on %s", login.Namespace, left, ends.Format("2 January 2006")),
		fmt.Sprintf("The one-year login of %s to Claude ends on %s UTC. After that its agent answers nothing until somebody logs in again.\n\n"+
			"Log in again %s. It lasts a year from then.",
			login.Namespace, ends.Format("2 January 2006 at 15:04"), where))
}
