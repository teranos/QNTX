package usage

// 「[Opus 5.6] A max rate kept on the node, for a cloud that keeps none of its own.」

import (
	"context"

	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] rateSaidAt is one length for every time, so the newest sorts last.」
const rateSaidAt = "2006-01-02T15:04:05.000000000Z"

// 「[Opus 5.6] rateSaid is what ROOT said of project at cloud, as this node keeps it.」
func (s *Usage) rateSaid(ctx context.Context, cloud, project string) (Rate, error) {
	rate := Rate{Last: Month}
	rows, err := s.nodeDB.QueryContext(ctx, `SELECT per, amount FROM usage_rate_said WHERE cloud = ? AND project = ? ORDER BY at`, cloud, project)
	if err != nil {
		return rate, errors.Wrapf(err, "the max at %s was not read", cloud)
	}
	defer rows.Close()
	for rows.Next() {
		var per string
		var amount float64
		if err := rows.Scan(&per, &amount); err != nil {
			return rate, errors.Wrapf(err, "a max at %s was not readable", cloud)
		}
		switch per {
		case Day:
			rate.Of.Day = amount
		case Week:
			rate.Of.Week = amount
		case Month:
			rate.Of.Month = amount
		}
		rate.Last = per
	}
	return rate, errors.Wrapf(rows.Err(), "the max at %s was not read whole", cloud)
}

// 「[Opus 5.6] sayRate keeps what ROOT said of project at cloud; no project is who is billed there.」
func (s *Usage) sayRate(ctx context.Context, cloud, project, per string, amount float64) error {
	_, err := s.nodeDB.ExecContext(ctx, `INSERT INTO usage_rate_said (cloud, project, per, amount, at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (cloud, project, per) DO UPDATE SET amount = excluded.amount, at = excluded.at`, cloud, project, per, amount, s.usageTime().UTC().Format(rateSaidAt))
	return errors.Wrapf(err, "the max a %s at %s was not kept", per, cloud)
}
