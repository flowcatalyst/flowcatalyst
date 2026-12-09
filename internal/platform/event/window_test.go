package event

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/timewindow"
	"github.com/flowcatalyst/go-sdk/usecase"
)

func TestEnforceWindow(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	const day = 24 * time.Hour
	at := func(d time.Duration) *time.Time { v := now.Add(d); return &v }

	t.Run("no bound: the last 24 hours, Until left open", func(t *testing.T) {
		p, w, err := EnforceWindow(FilterParams{}, now, 7)
		require.NoError(t, err)
		require.NotNil(t, p.Since)
		assert.True(t, p.Since.Equal(now.Add(-24*time.Hour)))
		assert.Nil(t, p.Until)
		assert.True(t, w.Defaulted)
	})
	t.Run("a week that sits more than 7 days back is allowed", func(t *testing.T) {
		p, _, err := EnforceWindow(FilterParams{Since: at(-20 * day), Until: at(-13 * day)}, now, 7)
		require.NoError(t, err)
		assert.True(t, p.Since.Equal(now.Add(-20*day)))
		assert.True(t, p.Until.Equal(now.Add(-13*day)))
	})
	t.Run("8 days is refused", func(t *testing.T) {
		_, _, err := EnforceWindow(FilterParams{Since: at(-20 * day), Until: at(-12 * day)}, now, 7)
		var ue *usecase.Error
		require.ErrorAs(t, err, &ue)
		assert.Equal(t, timewindow.TooLargeCode, ue.Code)
	})
	t.Run("a non-positive maximum is the default of 7 days", func(t *testing.T) {
		_, _, err := EnforceWindow(FilterParams{Since: at(-8 * day)}, now, 0)
		require.Error(t, err)
	})
}
