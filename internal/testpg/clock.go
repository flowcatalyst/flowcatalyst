//go:build integration

package testpg

import "time"

// NanoClock is time.Now in UTC with a part below the microsecond, as Linux's clock has (CI's
// runners) and macOS's never does (it counts microseconds). PostgreSQL keeps a timestamptz to the
// microsecond, so with this clock an instant read back from the database is never the one held in
// memory: a fixture that gives it to the code under test meets on every machine what the code
// meets on Linux.
func NanoClock() time.Time {
	return time.Now().UTC().Truncate(time.Microsecond).Add(789 * time.Nanosecond)
}
