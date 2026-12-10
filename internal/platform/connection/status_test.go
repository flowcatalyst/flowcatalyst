package connection

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Which statuses take a new direct job (owner's ruling 2026-12-10): ACTIVE
// and PAUSED (held), not DISABLED; and every status parses.
func TestStatusAcceptsNewJobs(t *testing.T) {
	for s, want := range map[Status]bool{StatusActive: true, StatusPaused: true, StatusDisabled: false, Status("OFF"): false} {
		assert.Equal(t, want, (&Connection{Status: s}).AcceptsNewJobs(), s)
	}
	for _, s := range []Status{StatusActive, StatusPaused, StatusDisabled} {
		got, ok := ParseStatus(string(s))
		assert.True(t, ok, s)
		assert.Equal(t, s, got)
	}
	_, ok := ParseStatus("OFF")
	assert.False(t, ok)
}
