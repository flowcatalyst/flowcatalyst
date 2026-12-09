package event

import (
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/timewindow"
)

// The time window of an event list read.
//
// msg_events_read is partitioned by created_at, so a filter no index answers in
// order (a rare type with a client, a source search, a subject) walks every
// partition unless the read carries a created_at range. EnforceWindow is the
// rule dispatchjob.EnforceWindow applies to dispatch jobs, for events.
const (
	// DefaultWindow is applied to a read that names no time bound.
	DefaultWindow = 24 * time.Hour
	// DefaultMaxWindowDays is the widest window used when the caller names no
	// positive maximum.
	DefaultMaxWindowDays = 7
)

// EnforceWindow holds p to a created_at window and reports it: the last
// DefaultWindow when p names no bound, otherwise as timewindow.Enforce (a
// window wider than maxDays days, non-positive: DefaultMaxWindowDays, is a 400
// WINDOW_TOO_LARGE). The window may sit anywhere in the retention. The
// returned params always carry Since; Until is the caller's.
func EnforceWindow(p FilterParams, now time.Time, maxDays int) (FilterParams, timewindow.Window, error) {
	if maxDays < 1 {
		maxDays = DefaultMaxWindowDays
	}
	from, w, err := timewindow.Enforce(p.Since, p.Until, now, DefaultWindow, time.Duration(maxDays)*24*time.Hour)
	if err != nil {
		return p, timewindow.Window{}, err
	}
	p.Since = &from
	return p, w, nil
}
