package dispatchjob

import (
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/timewindow"
)

// The time window of a dispatch-job list read.
//
// msg_dispatch_jobs_read is partitioned by created_at, so a created_at range is
// what lets a read touch a few partitions instead of all of them. Every
// list-shaped read (the list, list-raw, filter-options, the requeue-by-filter
// preview and run) therefore carries a window: the caller's since/until, or,
// when the caller names neither, the last DefaultWindow. A window wider than
// the configured maximum is refused. Lookups keyed by one job or one event
// (by id, by event, attempts, sign) are exempt: their key already bounds them.
const (
	// DefaultWindow is applied to a read that names no time bound.
	DefaultWindow = 24 * time.Hour
	// DefaultMaxWindowDays is the widest window a read may ask for unless
	// FC_DISPATCH_JOB_MAX_WINDOW_DAYS says otherwise.
	DefaultMaxWindowDays = 31

	// WindowTooLargeCode is the 400 code for a window beyond the maximum.
	WindowTooLargeCode = timewindow.TooLargeCode
)

// Window is the created_at range a read was held to, echoed to the caller.
type Window = timewindow.Window

// MaxWindow is the widest window for maxDays (non-positive: the default).
func MaxWindow(maxDays int) time.Duration {
	if maxDays < 1 {
		maxDays = DefaultMaxWindowDays
	}
	return time.Duration(maxDays) * 24 * time.Hour
}

// EnforceWindow holds p to a created_at window and reports it.
//
//   - No since, no until: the last DefaultWindow (since = now - 24h; no upper
//     bound in SQL, the reported "to" is now).
//   - since only: since .. now. until only: until-24h .. until (Defaulted is
//     true: the server supplied the missing bound).
//   - Both: as given; until before since is a 400 INVALID_WINDOW.
//
// A window wider than maxDays days (non-positive: DefaultMaxWindowDays) is a
// 400 WINDOW_TOO_LARGE. The returned params always carry Since; Until is the
// caller's (nil when they gave none: the reported "to" is then now).
func EnforceWindow(p FilterParams, now time.Time, maxDays int) (FilterParams, Window, error) {
	from, w, err := timewindow.Enforce(p.Since, p.Until, now, DefaultWindow, MaxWindow(maxDays))
	if err != nil {
		return p, Window{}, err
	}
	p.Since = &from // Until stays as the caller gave it (nil: open at the top)
	return p, w, nil
}
