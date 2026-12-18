package server

// "Set daily limit of 100 errors for the island per day owned by QNTX"
// "AND WHEN A DAILY CAP OF A PROJECT IS REACHED, that should become a clear live-activity on my phone"
// "And make it so I can increase the cap by 10 in the live activity"
// "That cap resets the next day"
// "+10 would mean most recent ten let it and sent to sentry"
//
// 「[Opus 5.5] Each Sentry project has a cap a UTC day (internal/logger, sentryPerDay). What it took is Sentry's own」
// 「[Opus 5.5] count, asked through the Sentry MCP server the node consumes, or what the node sent it, whichever is」
// 「[Opus 5.5] more: an error a page or the island sent Sentry itself is counted too. Past its cap the node sends the」
// 「[Opus 5.5] project nothing and keeps what it held back. +10 raises that day's cap by ten and sends the ten latest」
// 「[Opus 5.5] held back of it. The next UTC day has no raise, so the cap is whole again.」

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/teranos/QNTX/internal/logger"
	errors "github.com/teranos/sacred-error"
)

const (
	// 「[Opus 5.5] sentryRaisePath is where +10 is pressed, in the Sentry day element in QNTX-Web.」
	sentryRaisePath = "/api/sentry/raise"
	// 「[Opus 5.5] sentryRaisedBy is what one press raises a project's day by, and how many held back it sends.」
	sentryRaisedBy = 10
	// 「[Opus 5.5] sentryTookFor is how long what Sentry said it took stands before it is asked again.」
	sentryTookFor = 5 * time.Minute
	// 「[Opus 5.5] nodeSentryProject is the project of the node's own DSN, where am.toml names none.」
	nodeSentryProject = "qntx-go"
	// 「[Opus 5.5] sentryDayPath is each capped project's day, as the Sentry day element reads it.」
	sentryDayPath = "/api/sentry/day"
	// 「[Opus 5.5] sentryProjectPath is where a project is paused, resumed or given a cap a day, in the element.」
	sentryProjectPath = "/api/sentry/project"
)

// "QNTX can distribute error sentry projects because everything gets sent there anyways"
// 「[Opus 5.5] sentryProjectOfSource is the project of a source's errors once [sentry.projects] gives it a DSN.」
// 「[Claude] laye-app is laye's App, kept in laye's project with laye-front; c is C's Worker, in its own.」
var sentryProjectOfSource = map[string]string{
	"island": "qntx-island", "page": "qntx-app", "laye": "laye", "laye-app": "laye", "c": "c",
	// "I want errors centralised"
	// 「[Opus 5.5] Each sent to Sentry itself, or through the node into the node's project; now each is capped in its own.」
	"clean": "clean", "cleanapi": "cleanapi", "capy": "capy", "f42d": "f42d", "ground": "ground",
}

// 「[Opus 5.5] showToSentry sends one held back error: sacred-error's Shown.」
var showToSentry = func(made errors.Error) bool { return errors.Shown(made, nil) }

// 「[Opus 5.5] nodeProject is the project the node's own DSN sends to.」
// 「[Fable 5.2] By its slug, as a cap and Pause are kept: where am.toml says its id, a number, it is the node's own.」
func (s *QNTXServer) nodeProject() string {
	named := s.sentryConfig.Project
	if _, err := strconv.ParseUint(named, 10, 64); named == "" || err == nil {
		return nodeSentryProject
	}
	return named
}

// 「[Opus 5.5] projectOf is the project an error of source goes to: its own where [sentry.projects] gives it one,」
// 「[Opus 5.5] the node's otherwise, as sacred-error routes it (Reporting.Projects).」
// 「[Opus 5.5] CodeRabbit on #2015: a source [sentry.projects] gives a DSN that names no project here goes to a」
// 「[Opus 5.5] project the node does not know: "", with no cap, counted against no project's day.」
func (s *QNTXServer) projectOf(source string) string {
	if s.sentryConfig.Projects[source] == "" {
		return s.nodeProject()
	}
	return sentryProjectOfSource[source]
}

// 「[Opus 5.5] tookRead is what Sentry said a project took on a day, when it was asked, and what the node had」
// 「[Opus 5.5] sent it that day by then: what the node sends after is not yet in what Sentry said.」
type tookRead struct {
	day      string
	at       time.Time
	took     int
	nodeSent int
}

// 「[Opus 5.5] sentryTookToday is how many errors Sentry accepted of project since the UTC day began, and what the」
// 「[Opus 5.5] node had sent it when Sentry was asked; nodeSent is what the node sent it by now.」
func (s *QNTXServer) sentryTookToday(ctx context.Context, project string, now time.Time, nodeSent int) (tookRead, error) {
	now = now.UTC()
	day := now.Format(time.DateOnly)
	s.sentryTookMu.Lock()
	read, asked := s.sentryTookRead[project]
	s.sentryTookMu.Unlock()
	if asked && read.day == day && now.Sub(read.at) < sentryTookFor {
		return read, nil
	}
	call := s.sentryCall
	if call == nil {
		if _, _, err := s.grantOf(reportSentryServer); err != nil {
			return tookRead{}, err
		}
		call = s.sentryToolCall
	}
	arguments := map[string]any{
		"dataset": "errors", "projectSlug": project, "interval": "1d",
		"start": now.Truncate(24 * time.Hour).Format(time.RFC3339), "end": now.Format(time.RFC3339),
	}
	if s.sentryConfig.Organization != "" {
		arguments["organizationSlug"] = s.sentryConfig.Organization
	}
	if s.sentryConfig.API != "" {
		arguments["regionUrl"] = s.sentryConfig.API
	}
	said, err := call(ctx, "find_dropped_events", arguments)
	if err != nil {
		return tookRead{}, errors.Wrapf(err, "Sentry was not asked what %s took today", project)
	}
	var answer struct {
		Accepted []struct {
			Count int `json:"count"`
		} `json:"acceptedEvents"`
	}
	if err := json.Unmarshal(said, &answer); err != nil {
		return tookRead{}, errors.Wrapf(err, "what Sentry said %s took today does not read: %.300s", project, said)
	}
	took := 0
	for _, bucket := range answer.Accepted {
		took += bucket.Count
	}
	s.sentryTookMu.Lock()
	if s.sentryTookRead == nil {
		s.sentryTookRead = map[string]tookRead{}
	}
	read = tookRead{day: day, at: now, took: took, nodeSent: nodeSent}
	s.sentryTookRead[project] = read
	s.sentryTookMu.Unlock()
	return read, nil
}

// 「[Opus 5.5] nodeSentToday is how many errors the node sent project on day.」
func (s *QNTXServer) nodeSentToday(ctx context.Context, project, day string) (int, error) {
	rows, err := s.nodeDB.QueryContext(ctx,
		`SELECT source, COUNT(*) FROM errors_to_sentry WHERE day = ? AND sent = 1 GROUP BY source`, day)
	if err != nil {
		return 0, errors.Wrapf(err, "failed to count what the node sent Sentry on %s", day)
	}
	defer rows.Close()
	sent := 0
	for rows.Next() {
		var source string
		var many int
		if err := rows.Scan(&source, &many); err != nil {
			return 0, errors.Wrap(err, "failed to read what the node sent Sentry")
		}
		if s.projectOf(source) == project {
			sent += many
		}
	}
	return sent, errors.Wrap(rows.Err(), "failed to read every count of what the node sent Sentry")
}

// 「[Opus 5.5] projectSaid is what ROOT said of a project in the Sentry day element: its cap a day, 0 where」
// 「[Opus 5.5] it said none, and whether it is paused. Not read, nothing is said, and the warning says so.」
func (s *QNTXServer) projectSaid(ctx context.Context, project string) (perDay int, paused bool) {
	var said sql.NullInt64
	err := s.nodeDB.QueryRowContext(ctx,
		`SELECT per_day, paused FROM sentry_project_said WHERE project = ?`, project).Scan(&said, &paused)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		s.logger.Named("errors").Warnw("What was said of a project's cap and pause was not read: am.toml's cap stands, and it is not paused", "project", project, "error", err)
	}
	return int(said.Int64), paused
}

// 「[Opus 5.5] capOf is project's cap a day before any raise: what ROOT said in the element, else am.toml's; 0 is none.」
func (s *QNTXServer) capOf(ctx context.Context, project string) int {
	if said, _ := s.projectSaid(ctx, project); said > 0 {
		return said
	}
	return logger.SentryPerDayOf(project)
}

// 「[Opus 5.5] perDayOf is project's cap on day: its cap, raised by every +10 of that day; 0 is no cap.」
func (s *QNTXServer) perDayOf(ctx context.Context, project, day string) int {
	most := s.capOf(ctx, project)
	if most == 0 {
		return 0
	}
	var raised int
	if err := s.nodeDB.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(by), 0) FROM sentry_day_raised WHERE project = ? AND day = ?`, project, day).Scan(&raised); err != nil {
		s.logger.Named("errors").Warnw("A project's cap is read as not raised: its raises were not read", "project", project, "error", err)
	}
	return most + raised
}

// 「[Opus 5.5] dayFull is a project's day: what it took, by whose count, of what it takes today.」
type dayFull struct {
	Project string `json:"project"`
	Took    int    `json:"took"`
	PerDay  int    `json:"per_day"`
	// 「[Opus 5.5] CountedBy is who counted it: sentry, or the node where Sentry was not asked.」
	CountedBy string `json:"counted_by"`
	// 「[Opus 5.5] Paused is whether ROOT paused it: the node sends it nothing, and keeps what it holds back.」
	Paused bool `json:"paused"`
}

// 「[Opus 5.5] full is whether the project took its cap today.」
func (d dayFull) full() bool { return d.PerDay > 0 && d.Took >= d.PerDay }

// 「[Opus 5.5] projectDay is project's day now. Sentry not asked, the node's own count stands, and is said so.」
func (s *QNTXServer) projectDay(ctx context.Context, project string, now time.Time) (dayFull, error) {
	day := now.UTC().Format(time.DateOnly)
	sent, err := s.nodeSentToday(ctx, project, day)
	if err != nil {
		return dayFull{}, err
	}
	_, paused := s.projectSaid(ctx, project)
	today := dayFull{Project: project, Took: sent, PerDay: s.perDayOf(ctx, project, day), CountedBy: "node", Paused: paused}
	read, err := s.sentryTookToday(ctx, project, now, sent)
	if err != nil {
		s.logger.Named("errors").Warnw("A project's day is counted by the node alone: Sentry was not asked", "project", project, "error", err)
		return today, nil
	}
	today.CountedBy = "sentry"
	// 「[Opus 5.5] What Sentry said, and what the node sent it since: never less than what the node sent.」
	today.Took = max(read.took+sent-read.nodeSent, sent)
	return today, nil
}

// 「[Opus 5.5] daysFull is each project with a cap whose day is full, by project.」
func (s *QNTXServer) daysFull(ctx context.Context, now time.Time) ([]dayFull, error) {
	var full []dayFull
	for project := range logger.SentryPerDay() {
		today, err := s.projectDay(ctx, project, now)
		if err != nil {
			return nil, err
		}
		if today.full() {
			full = append(full, today)
		}
	}
	slices.SortFunc(full, func(a, b dayFull) int { return strings.Compare(a.Project, b.Project) })
	return full, nil
}

// 「[Opus 5.5] dayRaised is what +10 did: the project's cap today, and the held back errors it sent.」
type dayRaised struct {
	Project string   `json:"project"`
	Day     string   `json:"day"`
	PerDay  int      `json:"per_day"`
	Sent    []string `json:"sent"`
}

// 「[Opus 5.5] raiseDay raises project's cap today by ten and sends the ten latest of it held back today.」
//
// "+10 would mean most recent ten let it and sent to sentry"
// 「[Opus 5.5] The ten latest held back, whatever held them: the day's cap or the month's shade. ROOT pressed it.」
// 「[Opus 5.5] CodeRabbit on #2015: it runs under errorsWrite, as an ordinary send does, so no send takes the ten」
// 「[Opus 5.5] places it opens; what is held is read before the cap is raised, so a raise that fails raises」
// 「[Opus 5.5] nothing; and what it sends is sent and counted whether the press is still waited for or not.」
func (s *QNTXServer) raiseDay(ctx context.Context, project string, now time.Time) (dayRaised, error) {
	day := now.UTC().Format(time.DateOnly)
	if s.capOf(ctx, project) == 0 {
		return dayRaised{}, errors.Newf("%s has no cap a day to raise", project)
	}
	ctx = context.WithoutCancel(ctx)
	s.errorsWrite.Lock()
	defer s.errorsWrite.Unlock()
	type held struct {
		key  string
		made errors.Error
	}
	latest, err := func() ([]held, error) {
		rows, err := s.nodeDB.QueryContext(ctx, `
			SELECT o.key, o.source, k.error FROM errors_to_sentry o JOIN errors_kept k ON k.key = o.key
			WHERE o.day = ? AND o.sent = 0 ORDER BY o.at DESC, o.key`, day)
		if err != nil {
			return nil, errors.Wrapf(err, "what %s held back today was not read", project)
		}
		defer rows.Close()
		var latest []held
		for len(latest) < sentryRaisedBy && rows.Next() {
			var key, source, said string
			if err := rows.Scan(&key, &source, &said); err != nil {
				return nil, errors.Wrap(err, "failed to read an error held back from Sentry")
			}
			if s.projectOf(source) != project {
				continue
			}
			var made errors.Error
			if err := json.Unmarshal([]byte(said), &made); err != nil {
				s.logger.Named("errors").Warnw("An error held back from Sentry does not read, and is not sent", "key", key, "error", err)
				continue
			}
			latest = append(latest, held{key, made})
		}
		return latest, errors.Wrapf(rows.Err(), "what %s held back today was not read whole", project)
	}()
	if err != nil {
		return dayRaised{}, err
	}
	if _, err := s.nodeDB.ExecContext(ctx,
		`INSERT INTO sentry_day_raised (project, day, by) VALUES (?, ?, ?)
		 ON CONFLICT (project, day) DO UPDATE SET by = sentry_day_raised.by + excluded.by`,
		project, day, sentryRaisedBy); err != nil {
		return dayRaised{}, errors.Wrapf(err, "failed to raise the cap of %s on %s", project, day)
	}
	raised := dayRaised{Project: project, Day: day, PerDay: s.perDayOf(ctx, project, day), Sent: []string{}}
	// 「[Opus 5.5] CodeRabbit on #2015: each is counted against its day before it is sent. Not counted, it is not」
	// 「[Opus 5.5] sent, and stays held for the next +10; not sent, its count is taken back. Where that fails it」
	// 「[Opus 5.5] stays counted though it did not go: the day is never under what Sentry was sent.」
	for _, one := range latest {
		if _, err := s.nodeDB.ExecContext(ctx,
			`UPDATE errors_to_sentry SET sent = 1 WHERE key = ? AND day = ?`, one.key, day); err != nil {
			s.logger.Named("errors").Warnw("An error +10 would send was not counted against its day, and is not sent", "key", one.key, "error", err)
			continue
		}
		if !showToSentry(one.made) {
			if _, err := s.nodeDB.ExecContext(ctx,
				`UPDATE errors_to_sentry SET sent = 0 WHERE key = ? AND day = ?`, one.key, day); err != nil {
				s.logger.Named("errors").Warnw("An error +10 did not send stays counted against its day", "key", one.key, "error", err)
			}
			continue
		}
		raised.Sent = append(raised.Sent, one.key)
	}
	return raised, nil
}

// 「[Opus 5.5] HandleSentryRaise is +10 of a project: POST {"project": "<slug>"}. No line names this path, so ROOT」
// 「[Opus 5.5] alone reaches it, as the island's press carries it.」
func (s *QNTXServer) HandleSentryRaise(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var asked struct {
		Project string `json:"project"`
	}
	if err := json.NewDecoder(r.Body).Decode(&asked); err != nil || asked.Project == "" {
		s.answerWhole(w, http.StatusBadRequest, node.Make(errors.What{
			Severity: errors.Warn, Context: errors.Context{Surface: "sentry", Region: "day"},
			Title: "+10 names no project", Why: fmt.Sprint(err),
		}))
		return
	}
	raised, err := s.raiseDay(r.Context(), asked.Project, time.Now())
	if err != nil {
		writeWrappedError(w, s.logger, err, "the cap of "+asked.Project+" was not raised", http.StatusBadRequest)
		return
	}
	s.logger.Named("errors").Infow("A project's cap was raised for today", "project", raised.Project, "per_day", raised.PerDay, "sent", len(raised.Sent))
	writeJSON(w, http.StatusOK, raised)
}

// "an element for it in Web"
// 「[Opus 5.5] HandleSentryDay is each project with a cap, its day now: what it took, of what it takes today, by」
// 「[Opus 5.5] whose count, and whether it is full. GET. No line names this path, so ROOT alone reaches it.」
func (s *QNTXServer) HandleSentryDay(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	now := time.Now()
	projects := []sentryDayOf{}
	for project := range logger.SentryPerDay() {
		today, err := s.projectDay(r.Context(), project, now)
		if err != nil {
			writeWrappedError(w, s.logger, err, "the day of "+project+" was not read", http.StatusInternalServerError)
			return
		}
		projects = append(projects, sentryDayOf{dayFull: today, Full: today.full(), Cap: s.capOf(r.Context(), project)})
	}
	slices.SortFunc(projects, func(a, b sentryDayOf) int { return strings.Compare(a.Project, b.Project) })
	writeJSON(w, http.StatusOK, map[string]any{"day": now.UTC().Format(time.DateOnly), "raised_by": sentryRaisedBy, "projects": projects})
}

// 「[Opus 5.5] sentryDayOf is one project's day as the element reads it. Cap is its cap a day before today's」
// 「[Opus 5.5] +10s: PerDay less Cap is what +10 raised it today.」
type sentryDayOf struct {
	dayFull
	Full bool `json:"full"`
	Cap  int  `json:"cap"`
}

// "In the expanded row, you can either pause sending to sentry for that project, set a different daily cap, add 10 to the current daily cap"
// 「[Opus 5.5] sayOfProject keeps what ROOT said of project: paused or not, and its cap a day from now on, each」
// 「[Opus 5.5] only where said. A cap is at least 1: a project sent nothing is paused, not capped at 0.」
func (s *QNTXServer) sayOfProject(ctx context.Context, project string, paused *bool, perDay *int, now time.Time) (dayFull, error) {
	if _, capped := logger.SentryPerDay()[project]; !capped {
		return dayFull{}, errors.Newf("%s is no project with a cap a day", project)
	}
	if perDay != nil && *perDay < 1 {
		return dayFull{}, errors.Newf("a cap a day of %d is not one: pause %s to send it nothing", *perDay, project)
	}
	var said sql.NullInt64
	if perDay != nil {
		said = sql.NullInt64{Int64: int64(*perDay), Valid: true}
	}
	pause := sql.NullBool{}
	if paused != nil {
		pause = sql.NullBool{Bool: *paused, Valid: true}
	}
	if _, err := s.nodeDB.ExecContext(ctx, `
		INSERT INTO sentry_project_said (project, per_day, paused, at) VALUES (?, ?, COALESCE(?, 0), ?)
		ON CONFLICT (project) DO UPDATE SET
			per_day = COALESCE(excluded.per_day, sentry_project_said.per_day),
			paused  = COALESCE(?, sentry_project_said.paused),
			at      = excluded.at`,
		project, said, pause, now.UTC().Format(keptTime), pause); err != nil {
		return dayFull{}, errors.Wrapf(err, "what was said of %s was not kept", project)
	}
	return s.projectDay(ctx, project, now)
}

// 「[Opus 5.5] HandleSentryProject pauses, resumes or gives a cap a day to a project: POST {"project": "<slug>",」
// 「[Opus 5.5] "paused": true|false, "per_day": n}, each but project only where said. It answers the project's day.」
// 「[Opus 5.5] No line names this path, so ROOT alone reaches it.」
func (s *QNTXServer) HandleSentryProject(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var asked struct {
		Project string `json:"project"`
		Paused  *bool  `json:"paused"`
		PerDay  *int   `json:"per_day"`
	}
	if err := json.NewDecoder(r.Body).Decode(&asked); err != nil || asked.Project == "" || (asked.Paused == nil && asked.PerDay == nil) {
		s.answerWhole(w, http.StatusBadRequest, node.Make(errors.What{
			Severity: errors.Warn, Context: errors.Context{Surface: "sentry", Region: "day"},
			Title: "A project's say names no project, or says neither paused nor per_day", Why: fmt.Sprint(err),
		}))
		return
	}
	today, err := s.sayOfProject(r.Context(), asked.Project, asked.Paused, asked.PerDay, time.Now())
	if err != nil {
		writeWrappedError(w, s.logger, err, "what was said of "+asked.Project+" was not kept", http.StatusBadRequest)
		return
	}
	s.logger.Named("errors").Infow("What a project sends Sentry was said", "project", today.Project, "paused", today.Paused, "per_day", today.PerDay)
	writeJSON(w, http.StatusOK, sentryDayOf{dayFull: today, Full: today.full(), Cap: s.capOf(r.Context(), today.Project)})
}
