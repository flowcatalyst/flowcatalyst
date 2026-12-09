package timewindow

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/go-sdk/usecase"
)

func TestEnforce(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time { v := now.Add(d); return &v }
	const day = 24 * time.Hour
	def, max := 24*time.Hour, 7*day

	t.Run("neither bound: the last default, reported up to now", func(t *testing.T) {
		since, w, err := Enforce(nil, nil, now, def, max)
		require.NoError(t, err)
		assert.True(t, since.Equal(now.Add(-def)))
		assert.True(t, w.From.Equal(now.Add(-def)) && w.To.Equal(now) && w.Defaulted)
	})
	t.Run("since only: since to now", func(t *testing.T) {
		since, w, err := Enforce(at(-3*day), nil, now, def, max)
		require.NoError(t, err)
		assert.True(t, since.Equal(now.Add(-3*day)))
		assert.True(t, w.To.Equal(now))
		assert.False(t, w.Defaulted)
	})
	t.Run("until only: a default span below until, defaulted", func(t *testing.T) {
		until := at(-10 * day)
		since, w, err := Enforce(nil, until, now, def, max)
		require.NoError(t, err)
		assert.True(t, since.Equal(until.Add(-def)))
		assert.True(t, w.To.Equal(*until))
		assert.True(t, w.Defaulted)
	})
	t.Run("both: as given", func(t *testing.T) {
		since, w, err := Enforce(at(-5*day), at(-4*day), now, def, max)
		require.NoError(t, err)
		assert.True(t, since.Equal(now.Add(-5*day)))
		assert.True(t, w.From.Equal(since) && w.To.Equal(now.Add(-4*day)))
		assert.False(t, w.Defaulted)
	})
	t.Run("until before since is INVALID_WINDOW", func(t *testing.T) {
		_, _, err := Enforce(at(-time.Hour), at(-2*time.Hour), now, def, max)
		var ue *usecase.Error
		require.ErrorAs(t, err, &ue)
		assert.Equal(t, InvalidCode, ue.Code)
	})
	t.Run("the exact maximum is allowed, a second over is refused", func(t *testing.T) {
		_, _, err := Enforce(at(-max), at(0), now, def, max)
		require.NoError(t, err)
		_, _, err = Enforce(at(-max-time.Second), at(0), now, def, max)
		var ue *usecase.Error
		require.ErrorAs(t, err, &ue)
		assert.Equal(t, TooLargeCode, ue.Code)
		assert.Contains(t, ue.Message, "at most 7 days may be read at once")
	})
	t.Run("a week anywhere in the past is allowed", func(t *testing.T) {
		_, w, err := Enforce(at(-30*day), at(-23*day), now, def, max)
		require.NoError(t, err)
		assert.Equal(t, 7*day, w.To.Sub(w.From))
	})
	t.Run("bounds are normalised to UTC", func(t *testing.T) {
		zone := time.FixedZone("x", 5*3600)
		s, u := now.Add(-time.Hour).In(zone), now.In(zone)
		since, w, err := Enforce(&s, &u, now, def, max)
		require.NoError(t, err)
		assert.Equal(t, time.UTC, since.Location())
		assert.Equal(t, time.UTC, w.From.Location())
		assert.Equal(t, time.UTC, w.To.Location())
	})
}
