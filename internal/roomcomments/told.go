package roomcomments

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	errors "github.com/teranos/sacred-error"

	"github.com/teranos/QNTX/internal/governance"
)

// "everything that was in the room since the agent was told gets told all at
// once as one turn"

// Said is one message of a room, as a turn is told it.
type Said struct{ Sender, Body, At string }

// Told is, for each agent in each room, when the last message it was told was
// said. A provider's messages carry no ID to keep, and read by time.
type Told struct{ DB *sql.DB }

// Mark is when the last message the agent was told in the room was said, empty
// when it was never told.
func (t Told) Mark(ctx context.Context, room, agent string) (string, error) {
	var at string
	err := t.DB.QueryRowContext(ctx, `SELECT told_at FROM room_agent_told WHERE room=? AND agent=?`, room, agent).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return at, errors.Wrap(err, "what the agent was last told was not read")
}

// Keep says the agent was told up to the message said at this time.
func (t Told) Keep(ctx context.Context, room, agent, at string) error {
	_, err := t.DB.ExecContext(ctx, `INSERT INTO room_agent_told(room,agent,told_at) VALUES(?,?,?)
		ON CONFLICT(room,agent) DO UPDATE SET told_at=excluded.told_at`, room, agent, at)
	return errors.Wrap(err, "what the agent was told was not kept")
}

// Back puts the mark where it was before a telling that did not reach the
// room: at was, or none when the agent had never been told.
func (t Told) Back(ctx context.Context, room, agent, was string) error {
	if was != "" {
		return t.Keep(ctx, room, agent, was)
	}
	_, err := t.DB.ExecContext(ctx, `DELETE FROM room_agent_told WHERE room=? AND agent=?`, room, agent)
	return errors.Wrap(err, "what the agent was told was not put back")
}

// roomTime is a time as a room says it: RFC3339 to the microsecond, in UTC.
const roomTime = "2006-01-02T15:04:05.000000Z"

// ReadFrom is the time to read a room from, for an agent last told the message
// said at told. A room reads at or after a time, so this is the next
// millisecond, the finest a room says. It holds the message said at told out,
// and a message said in that same millisecond but after it with it.
func ReadFrom(told string) (string, error) {
	at, err := time.Parse(time.RFC3339Nano, told)
	if err != nil {
		return "", errors.Wrapf(err, "%q is no time", told)
	}
	return at.UTC().Add(time.Millisecond).Format(roomTime), nil
}

// "Don't wake me for my own words"
// "Drop the Switch Trust pii/phone lines from what wakes me"

// Unheard is whether a message is left out of what a turn is told: the agent's
// own words, its App's comments said back into the room, and Switch Trust's
// flags on them. The room keeps them.
func Unheard(s Said, agent string) bool {
	switch strings.ToLower(s.Sender) {
	case strings.ToLower(agent), "sbvh-qntx":
		return true
	}
	return trustFlag.MatchString(strings.TrimSpace(s.Body))
}

// trustFlag is the whole of a message Switch Trust says to flag another: a
// comment that only quotes it is still heard.
var trustFlag = regexp.MustCompile(`^⚠️\s*_Switch Trust flagged this message \([^)\n]*\)\._$`)

// "also, multiple comments are like one item per pr, and each pr is its own thing, but it can be said in digest form"
// "like, links to things already condenses"
// "so we dont even need to show full urls"
//
// Digest is what a turn is told of what the room said: each pull request
// once, in short form, by its repository and number, who said something on
// it and when last; GitHub holds what they said, and the agent reads it
// there. What else was said in the room is told as it was said, by who said
// it, oldest first.
func Digest(said []Said, truncated bool) string {
	var out strings.Builder
	out.WriteString(governance.Say("room-said-since") + "\n")
	if truncated {
		out.WriteString(governance.Say("room-older-unread") + "\n")
	}
	type pull struct {
		repo   string
		number int64
		by     []string
		times  int
		last   string
	}
	var pulls []*pull
	var rest []Said
	for _, s := range said {
		repo, number, of := PullOf(strings.TrimSpace(s.Body))
		if !of {
			rest = append(rest, s)
			continue
		}
		at := slices.IndexFunc(pulls, func(p *pull) bool { return p.repo == repo && p.number == number })
		if at < 0 {
			pulls = append(pulls, &pull{repo: repo, number: number})
			at = len(pulls) - 1
		}
		p := pulls[at]
		p.times++
		p.last = s.At
		if !slices.Contains(p.by, s.Sender) {
			p.by = append(p.by, s.Sender)
		}
	}
	if len(pulls) > 0 {
		out.WriteString("\n")
	}
	for _, p := range pulls {
		said := "1 message"
		if p.times > 1 {
			said = fmt.Sprintf("%d messages", p.times)
		}
		fmt.Fprintf(&out, "- %s #%d: %s, by %s, the last at %s\n", p.repo, p.number, said, strings.Join(p.by, " and "), p.last)
	}
	for _, s := range rest {
		fmt.Fprintf(&out, "\n[%s] %s:\n%s\n", s.At, s.Sender, strings.TrimSpace(s.Body))
	}
	return out.String()
}
