package storage

import (
	"context"
	"database/sql"
	"time"

	"github.com/teranos/QNTX/internal/sqlclose"
	errors "github.com/teranos/sacred-error"
)

const madeIn = `SELECT CAST(strftime('%s', timestamp) AS INTEGER) / ? * ? AS at, COUNT(*)
	FROM attestations WHERE timestamp >= ? AND timestamp <= ? GROUP BY at`

// 「[Opus 5.6] asTheStoreWrites is a time as the store keeps it (to_rfc3339 in ats-sqlite). Times are」
// 「[Opus 5.6] compared as text, where one ending in Z comes after the same time ending in +00:00.」
const asTheStoreWrites = "2006-01-02T15:04:05.999999999-07:00"

// "Software needs to be more lean, more based on what is actually happening."
//
// 「[Opus 5.6] MadeIn says how many attestations were made in [start, end], by the start of each `every`」
// 「[Opus 5.6] in Unix seconds. idx_attestations_window answers it alone: no attestation is read.」
func MadeIn(ctx context.Context, db *sql.DB, start, end time.Time, every time.Duration) (_ map[int64]int, err error) {
	seconds := int64(every / time.Second)
	if seconds <= 0 {
		return nil, errors.Newf("attestations are counted by whole seconds, not by %s", every)
	}
	rows, err := db.QueryContext(ctx, madeIn,
		seconds, seconds, start.UTC().Format(asTheStoreWrites), end.UTC().Format(asTheStoreWrites))
	if err != nil {
		return nil, errors.Wrapf(err, "the attestations made from %s to %s were not counted", start.Format(time.RFC3339), end.Format(time.RFC3339))
	}
	defer func() { err = sqlclose.With(err, rows.Close(), "rows for MadeIn") }()
	made := map[int64]int{}
	for rows.Next() {
		var at sql.NullInt64
		var count int
		if err := rows.Scan(&at, &count); err != nil {
			return nil, errors.Wrap(err, "a count of attestations was not read")
		}
		if !at.Valid {
			return nil, errors.Newf("%d attestations hold a time that is none", count)
		}
		made[at.Int64] = count
	}
	return made, errors.Wrap(rows.Err(), "the counts of attestations were not all read")
}
