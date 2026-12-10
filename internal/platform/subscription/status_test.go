package subscription

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Which statuses make jobs (owner's ruling 2026-12-10): ACTIVE and PAUSED
// (held), not DISABLED; and an unknown stored value makes none.
func TestStatusMakesJobs(t *testing.T) {
	assert.True(t, StatusActive.MakesJobs())
	assert.True(t, StatusPaused.MakesJobs())
	assert.False(t, StatusDisabled.MakesJobs())
	assert.False(t, Status("OFF").MakesJobs())
	for _, s := range []Status{StatusActive, StatusPaused, StatusDisabled} {
		got, ok := ParseStatus(string(s))
		assert.True(t, ok, s)
		assert.Equal(t, s, got)
	}
	_, ok := ParseStatus("OFF")
	assert.False(t, ok)
}
