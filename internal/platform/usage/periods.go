// Package usage is the platform's metering (docs/metering-spec.md): the ledger of usage entries,
// the counters per client, meter and UTC window, quotas and the check, and the usage statements.
package usage

import "time"

// WindowKind is a counter window: a UTC hour, day or calendar month.
type WindowKind string

// The window kinds.
const (
	WindowHour  WindowKind = "HOUR"
	WindowDay   WindowKind = "DAY"
	WindowMonth WindowKind = "MONTH"
)

// The rules of section 3.4 of the specification.
const (
	// MaxFutureSkew: an occurredAt further ahead than this is late (counted at its arrival).
	MaxFutureSkew = 5 * time.Minute
	// MaxAhead: an occurredAt further ahead than this is refused (no partition holds it).
	MaxAhead = 31 * 24 * time.Hour
)

// Window is one counter window.
type Window struct {
	Kind       WindowKind
	Start, End time.Time
}

// MonthStart is the first instant of t's UTC calendar month.
func MonthStart(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// Windows are the hour, day and month t falls in, in UTC, in that order.
func Windows(t time.Time) [3]Window {
	t = t.UTC()
	hour := t.Truncate(time.Hour)
	day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	month := MonthStart(t)
	return [3]Window{
		{WindowHour, hour, hour.Add(time.Hour)},
		{WindowDay, day, day.AddDate(0, 0, 1)},
		{WindowMonth, month, month.AddDate(0, 1, 0)},
	}
}

// CloseAt is the instant the statement of period (a month start) closes: the first of the next
// month plus graceDays.
func CloseAt(period time.Time, graceDays int) time.Time {
	return MonthStart(period).AddDate(0, 1, graceDays)
}

// OpenPeriodStart is the start of the oldest period still open at now: the previous month while
// its statement has not closed, else the current month.
func OpenPeriodStart(now time.Time, graceDays int) time.Time {
	current := MonthStart(now)
	previous := current.AddDate(0, -1, 0)
	if now.UTC().Before(CloseAt(previous, graceDays)) {
		return previous
	}
	return current
}

// CountedAt is the instant whose windows an entry that happened at occurredAt and arrives at now
// counts in, and whether it is late: occurredAt, unless it is more than MaxFutureSkew ahead, before
// the open period, or in a period the close job has closed (closedThrough, the latest closed
// period; the zero time when none is), when it is now and late.
func CountedAt(occurredAt, now time.Time, graceDays int, closedThrough time.Time) (time.Time, bool) {
	occurredAt, now = occurredAt.UTC(), now.UTC()
	if occurredAt.After(now.Add(MaxFutureSkew)) || occurredAt.Before(OpenPeriodStart(now, graceDays)) ||
		!MonthStart(occurredAt).After(closedThrough) {
		return now, true
	}
	return occurredAt, false
}

// ClosablePeriod is the latest period whose statement may close at now: the previous month once
// its grace has passed, else the one before.
func ClosablePeriod(now time.Time, graceDays int) time.Time {
	p := MonthStart(now).AddDate(0, -1, 0)
	if now.UTC().Before(CloseAt(p, graceDays)) {
		p = p.AddDate(0, -1, 0)
	}
	return p
}

// Period formats a period (a month start) as YYYY-MM.
func Period(t time.Time) string { return MonthStart(t).Format("2006-01") }

// ParsePeriod reads YYYY-MM as the month's first instant in UTC.
func ParsePeriod(s string) (time.Time, bool) {
	t, err := time.ParseInLocation("2006-01", s, time.UTC)
	if err != nil || t.Format("2006-01") != s {
		return time.Time{}, false
	}
	return t, true
}
