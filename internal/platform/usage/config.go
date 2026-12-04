package usage

import "time"

// Config is the platform's metering configuration (docs/metering-spec.md section 10).
type Config struct {
	// RetentionDays: ledger and counter partitions are dropped when their month ends before now
	// minus this (FC_USAGE_RETENTION_DAYS, default 400, at least MinRetentionDays).
	RetentionDays int
	// GraceDays: days after a month before its statement closes (FC_USAGE_STATEMENT_GRACE_DAYS,
	// default 3, 0 to 27).
	GraceDays int
	// CloseInterval: how often the close job looks for a period to close (FC_USAGE_CLOSE_INTERVAL,
	// default 10 minutes).
	CloseInterval time.Duration
}

// The defaults and bounds of Config.
const (
	DefaultRetentionDays = 400
	MinRetentionDays     = 62
	DefaultGraceDays     = 3
	MaxGraceDays         = 27
	DefaultCloseInterval = 10 * time.Minute
)

// WithDefaults fills unset fields and clamps the others into their bounds. GraceDays < 0 means
// unset (0 is a valid grace).
func (c Config) WithDefaults() Config {
	if c.RetentionDays <= 0 {
		c.RetentionDays = DefaultRetentionDays
	}
	c.RetentionDays = max(c.RetentionDays, MinRetentionDays)
	if c.GraceDays < 0 {
		c.GraceDays = DefaultGraceDays
	}
	c.GraceDays = min(c.GraceDays, MaxGraceDays)
	if c.CloseInterval <= 0 {
		c.CloseInterval = DefaultCloseInterval
	}
	return c
}

// OldestAccepted is the oldest occurredAt ingest takes at now: older ones are in no partition.
func (c Config) OldestAccepted(now time.Time) time.Time {
	return now.UTC().AddDate(0, 0, -c.WithDefaults().RetentionDays)
}
