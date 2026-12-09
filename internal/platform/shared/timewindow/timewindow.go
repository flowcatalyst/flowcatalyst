// Package timewindow is the rule that holds a list-shaped read to a bounded
// created_at range.
//
// The firehose tables (dispatch jobs, events) are partitioned by created_at, so
// a created_at range is what lets a read touch a few partitions instead of all
// of them. A read that names no bound gets a default span; a range wider than
// the maximum is refused rather than clipped.
package timewindow

import (
	"fmt"
	"time"

	"github.com/flowcatalyst/go-sdk/usecase"
)

const (
	// TooLargeCode is the 400 code for a window beyond the maximum.
	TooLargeCode = "WINDOW_TOO_LARGE"
	// InvalidCode is the 400 code for an until before its since.
	InvalidCode = "INVALID_WINDOW"
)

// Window is the created_at window a list-shaped read covers.
type Window struct {
	From, To time.Time
	// Defaulted is true when the server supplied a bound the caller left out.
	Defaulted bool
}

// Enforce holds a read to a window and reports it.
//
//   - No since, no until: the last def (since = now - def; no upper bound to
//     apply, the reported To is now).
//   - since only: since .. now. until only: until-def .. until (Defaulted:
//     the server supplied the missing bound).
//   - Both: as given; until before since is a 400 INVALID_WINDOW.
//
// A window wider than max is a 400 WINDOW_TOO_LARGE. It returns the since to
// apply (always set, UTC) and the window to report; the caller's until is
// applied as given (nil when they gave none).
func Enforce(since, until *time.Time, now time.Time, def, max time.Duration) (time.Time, Window, error) {
	w := Window{To: now}
	switch {
	case since == nil && until == nil:
		w.From, w.Defaulted = now.Add(-def), true
	case since != nil && until == nil:
		w.From = *since
	case since == nil && until != nil:
		w.To = *until
		w.From, w.Defaulted = until.Add(-def), true
	default:
		w.From, w.To = *since, *until
		if w.To.Before(w.From) {
			return time.Time{}, Window{}, usecase.Validation(InvalidCode, "until must not be before since")
		}
	}

	w.From, w.To = w.From.UTC(), w.To.UTC()
	if w.To.Sub(w.From) > max {
		return time.Time{}, Window{}, usecase.Validation(TooLargeCode,
			fmt.Sprintf("the time window is %s; at most %d days may be read at once (narrow since/until)",
				w.To.Sub(w.From).Round(time.Minute), int(max/(24*time.Hour))))
	}
	return w.From, w, nil
}
