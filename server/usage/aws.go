package usage

// "max rate: X day | Y week | Z month"
// 「[Opus 5.6] The max rate at AWS: kept on the node, against what the budget there says. The budget says the month alone,」
// 「[Opus 5.6] so the node keeps each reading, and a day is what the month grew by. Cost Explorer says days, at $0.01 asked.」

import (
	"context"
	"time"

	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] awsDay is the month's cost as first and as last read on one day.」
type awsDay struct {
	day         time.Time
	first, last float64
}

// 「[Opus 5.6] awsKeep keeps what the month of account had cost when AWS last counted it, at.」
func (s *Usage) awsKeep(ctx context.Context, account string, at time.Time, cost float64) error {
	_, err := s.nodeDB.ExecContext(ctx, `INSERT INTO usage_aws_read (account, day, first, last) VALUES (?, ?, ?, ?)
		ON CONFLICT (account, day) DO UPDATE SET last = excluded.last`, account, at.UTC().Format(time.DateOnly), cost, cost)
	return errors.Wrapf(err, "what %s cost at AWS was not kept", account)
}

// 「[Opus 5.6] awsMoved refuses a cost that moved while the time AWS says it counted at did not: its day is not known.」
func (s *Usage) awsMoved(cost float64, at time.Time) error {
	s.cloudsMu.Lock()
	defer s.cloudsMu.Unlock()
	if before := s.clouds["AWS"]; s.awsAt.Equal(at) && before.Cost != cost {
		return errors.Newf("AWS said $%.3f and then $%.3f, both as counted at %s, so the day it was spent on is not known", before.Cost, cost, at.Format(time.RFC3339))
	}
	return nil
}

// 「[Opus 5.6] awsDays is every day read of account since the month before now's, the oldest first.」
func (s *Usage) awsDays(ctx context.Context, account string, now time.Time) ([]awsDay, error) {
	rows, err := s.nodeDB.QueryContext(ctx, `SELECT day, first, last FROM usage_aws_read WHERE account = ? AND day >= ? ORDER BY day`,
		account, Began(Month, now).AddDate(0, -1, 0).Format(time.DateOnly))
	if err != nil {
		return nil, errors.Wrapf(err, "what %s cost at AWS was not read back", account)
	}
	defer rows.Close()
	var days []awsDay
	for rows.Next() {
		var day string
		var one awsDay
		if err := rows.Scan(&day, &one.first, &one.last); err != nil {
			return nil, errors.Wrapf(err, "a day of %s at AWS was not readable", account)
		}
		if one.day, err = time.Parse(time.DateOnly, day); err != nil {
			return nil, errors.Wrapf(err, "a day of %s at AWS is %q, which is no day", account, day)
		}
		days = append(days, one)
	}
	return days, errors.Wrapf(rows.Err(), "the days of %s at AWS were not read whole", account)
}

// 「[Opus 5.6] awsGrew is what days, the oldest first, came to since began. A month begins at nothing; the first day ever」
// 「[Opus 5.6] read counts from its first reading. A day no reading was of is in the next one that was.」
func awsGrew(days []awsDay, began time.Time) float64 {
	sum := 0.0
	for i, one := range days {
		if one.day.Before(began) {
			continue
		}
		before := one.first
		if i > 0 {
			before = 0
			if days[i-1].day.Month() == one.day.Month() {
				before = days[i-1].last
			}
		}
		sum += one.last - before
	}
	return sum
}

// 「[Opus 5.6] awsInto puts what AWS cost so far beside what ROOT said it may, on who is billed and on the account.」
// 「[Opus 5.6] at is when AWS last counted: a month it did not count yet has cost nothing so far.」
func (s *Usage) awsInto(ctx context.Context, said *Cloud, at, now time.Time) error {
	if at.IsZero() || len(said.Projects) == 0 {
		return nil
	}
	account := said.Projects[0]
	days, err := s.awsDays(ctx, account.Name, now)
	if err != nil {
		return err
	}
	if at.Before(Began(Month, now)) {
		account.Cost, account.PerDay = 0, 0
		said.Until = usageNextMonth(now).Format(time.RFC3339)
	}
	took := Each{Day: awsGrew(days, Began(Day, now)), Week: awsGrew(days, Began(Week, now)), Month: account.Cost}
	budget := account.Limit
	rate := func(project string) (*Rate, error) {
		rate, err := s.rateSaid(ctx, "AWS", project)
		if err != nil {
			return nil, err
		}
		// 「[Opus 5.6] Until ROOT says a month's max here, it is the one the budget at AWS holds.」
		var said bool
		if err := s.nodeDB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM usage_rate_said WHERE cloud = 'AWS' AND project = ? AND per = ?)`, project, Month).Scan(&said); err != nil {
			return nil, errors.Wrap(err, "whether a month's max was said at AWS was not read")
		}
		if !said {
			rate.Of.Month = budget
		}
		rate.Took = took
		return &rate, nil
	}
	whole, err := rate("")
	if err != nil {
		return err
	}
	if account.Rate, err = rate(account.Name); err != nil {
		return err
	}
	account.Limit = account.Rate.Of.Month
	said.Cost, said.PerDay, said.Limit, said.Rate = account.Cost, account.PerDay, whole.Of.Month, whole
	// 「[Opus 5.6] A new list: the one said came with is what the node keeps between two readings.」
	said.Projects = []CloudProject{account}
	if week := Began(Week, now); said.Why == "" && (len(days) == 0 || !days[0].day.Before(week)) {
		if len(days) > 0 {
			week = days[0].day
		}
		said.Why = "this week at AWS is counted from the node's first reading, on " + week.Format(time.DateOnly)
	}
	return nil
}

// 「[Opus 5.6] awsRate keeps a max of who is billed at AWS, or of the account the budget is in.」
func (s *Usage) awsRate(ctx context.Context, project, per string, amount float64) (string, error) {
	s.cloudsMu.Lock()
	said := s.clouds["AWS"]
	s.cloudsMu.Unlock()
	if len(said.Projects) == 0 {
		return "am.toml's [usage.aws] names no budget, or it was not read yet", nil
	}
	if account := said.Projects[0].Name; project != "" && project != account {
		return "the budget at AWS counts " + account + ", and not " + project, nil
	}
	return "", s.sayRate(ctx, "AWS", project, per, amount)
}
