package storage

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/ats/types"
)

// "y attestations got created per namespace"
func TestAttestationsAreCountedByWhenTheyWereMade(t *testing.T) {
	store, db := createTestStore(t)
	start := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	end := start.Add(7 * 24 * time.Hour)
	for i, at := range []time.Time{
		start.Add(-time.Second), start, start.Add(500 * time.Millisecond), start.Add(3*time.Hour - time.Second),
		start.Add(3 * time.Hour), end.Add(-time.Second), end, end.Add(500 * time.Millisecond),
	} {
		require.NoError(t, store.CreateAttestation(&types.As{
			ID: fmt.Sprintf("AS-%d", i), Subjects: []string{"tim"}, Predicates: []string{"said"}, Contexts: []string{"garden"},
			Actors: []string{"did:key:z6Mkgarden"}, Timestamp: at, CreatedAt: at, Source: "test",
		}))
	}

	made, err := MadeIn(context.Background(), db, start, end, 3*time.Hour)
	require.NoError(t, err)
	assert.Equal(t, map[int64]int{
		start.Unix():                    3,
		start.Add(3 * time.Hour).Unix(): 1,
		end.Add(-3 * time.Hour).Unix():  1,
		end.Unix():                      1,
	}, made)

	_, err = MadeIn(context.Background(), db, start, end, time.Millisecond)
	assert.Error(t, err, "a part of a second is no bucket")
}

// 「[Opus 5.6] On 2026-12-25 q read every attestation of its week whole to count them: 96 s of the」
// 「[Opus 5.6] mail's 104.」
func TestCountingAttestationsReadsNone(t *testing.T) {
	_, db := createTestStore(t)
	rows, err := db.Query(`explain query plan `+madeIn, 10800, 10800, `2026-12-18T00:00:00Z`, `2026-12-25T00:00:00Z`)
	require.NoError(t, err)
	defer func() { require.NoError(t, rows.Close()) }()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		require.NoError(t, rows.Scan(&id, &parent, &unused, &detail))
		plan = append(plan, detail)
	}
	require.NoError(t, rows.Err())
	assert.Contains(t, strings.Join(plan, "\n"), "USING COVERING INDEX")
}
