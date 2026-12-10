package dispatchjob

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey"
)

func TestKeyMatchWhere_EmitsOnlyNonEmptyBranches(t *testing.T) {
	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

	t.Run("events only omits OR and unnest", func(t *testing.T) {
		sql, args := ListSQL(FilterParams{
			Since: &t1,
			Until: &t2,
			byKey: &keyMatch{eventIDs: []string{"ev_1", "ev_2"}},
		})
		assert.Contains(t, sql, "event_id = ANY(")
		assert.NotContains(t, sql, " OR ")
		assert.NotContains(t, sql, "unnest(")
		assert.Contains(t, sql, "created_at >= ")
		assert.Contains(t, sql, "created_at <= ")
		require.Len(t, args, 4) // since, until, eventIDs, limit
	})

	t.Run("jobs only omits OR and event_id", func(t *testing.T) {
		sql, args := ListSQL(FilterParams{
			byKey: &keyMatch{jobs: []searchkey.Hit{{ID: "dj_1", CreatedAt: t1}}},
		})
		assert.Contains(t, sql, "unnest(")
		assert.NotContains(t, sql, " OR ")
		assert.NotContains(t, sql, "event_id = ANY")
		require.Len(t, args, 3) // ids, ats, limit
	})

	t.Run("both branches combined with OR", func(t *testing.T) {
		sql, args := ListSQL(FilterParams{
			byKey: &keyMatch{
				eventIDs: []string{"ev_1"},
				jobs:     []searchkey.Hit{{ID: "dj_1", CreatedAt: t1}},
			},
		})
		assert.Contains(t, sql, "(event_id = ANY(")
		assert.Contains(t, sql, " OR (id, created_at) IN (SELECT k.i, k.c FROM unnest(")
		require.Len(t, args, 4) // eventIDs, ids, ats, limit
	})
}

func TestHitBounds(t *testing.T) {
	t1 := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)

	minAt, maxAt := hitBounds(
		[]searchkey.Hit{{ID: "e1", CreatedAt: t2}},
		[]searchkey.Hit{{ID: "j1", CreatedAt: t3}, {ID: "j2", CreatedAt: t1}},
	)
	assert.True(t, minAt.Equal(t1))
	assert.True(t, maxAt.Equal(t3))

	minAt, maxAt = hitBounds([]searchkey.Hit{{ID: "e1", CreatedAt: t2}}, nil)
	assert.True(t, minAt.Equal(t2))
	assert.True(t, maxAt.Equal(t2))
}
