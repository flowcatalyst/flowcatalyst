package mail

import (
	"strconv"
	"strings"
	"time"
)

// Config is the platform's mail configuration (docs/mail-spec.md; every FC_MAIL_* setting but the
// providers', which provider.FromEnv reads).
type Config struct {
	// NonProduction is FC_MAIL_ENVIRONMENT=non-production: the sandbox applies and the log provider
	// is allowed (section 5.7).
	NonProduction bool
	// SandboxAllow: the addresses ("zoe@example.com") and domains ("@example.com") a non-production
	// environment delivers to, lower case (FC_MAIL_SANDBOX_ALLOW).
	SandboxAllow []string
	// SandboxCatchall receives the copies the sandbox does not deliver (FC_MAIL_SANDBOX_CATCHALL).
	SandboxCatchall string
	// PlatformDomain is the platform's own sending domain (FC_MAIL_PLATFORM_DOMAIN): the default
	// sender {applicationCode}@{PlatformDomain} (section 7.3).
	PlatformDomain string

	SendInterval    time.Duration // FC_MAIL_SEND_INTERVAL, 1s
	SendBatch       int           // FC_MAIL_SEND_BATCH, 100
	SendConcurrency int           // FC_MAIL_SEND_CONCURRENCY, 16
	MaxHold         time.Duration // FC_MAIL_MAX_HOLD, 7 days
	SurgeMin        int64         // FC_MAIL_SURGE_MIN, 200
	SurgeFactor     int64         // FC_MAIL_SURGE_FACTOR, 10

	RetentionDays     int // FC_MAIL_RETENTION_DAYS, 400 (at least 31)
	BodyRetentionDays int // FC_MAIL_BODY_RETENTION_DAYS, 7 (0 keeps none once final); -1 is unset
}

// The defaults (docs/mail-spec.md sections 4, 5 and 12).
const (
	DefaultSendInterval     = time.Second
	DefaultSendBatch        = 100
	DefaultSendConcurrency  = 16
	DefaultMaxHold          = 7 * 24 * time.Hour
	DefaultHold             = 24 * time.Hour
	DefaultSurgeMin         = 200
	DefaultSurgeFactor      = 10
	DefaultRetentionDays    = 400
	MinRetentionDays        = 31
	DefaultBodyRetention    = 7
	DefaultIngestRate       = 50
	DefaultIngestBurst      = 500
	DefaultRecipientPerHour = 20
	DefaultRecipientPerDay  = 100
	IngestKeyRetention      = 7 * 24 * time.Hour
	SendLease               = 5 * time.Minute
	PausedRecheck           = time.Minute
	SurgeWindow             = 5 * time.Minute
)

// WithDefaults fills unset fields.
func (c Config) WithDefaults() Config {
	if c.SendInterval <= 0 {
		c.SendInterval = DefaultSendInterval
	}
	if c.SendBatch <= 0 {
		c.SendBatch = DefaultSendBatch
	}
	if c.SendConcurrency <= 0 {
		c.SendConcurrency = DefaultSendConcurrency
	}
	if c.MaxHold <= 0 {
		c.MaxHold = DefaultMaxHold
	}
	if c.SurgeMin <= 0 {
		c.SurgeMin = DefaultSurgeMin
	}
	if c.SurgeFactor <= 0 {
		c.SurgeFactor = DefaultSurgeFactor
	}
	if c.RetentionDays <= 0 {
		c.RetentionDays = DefaultRetentionDays
	}
	c.RetentionDays = max(c.RetentionDays, MinRetentionDays)
	if c.BodyRetentionDays < 0 {
		c.BodyRetentionDays = DefaultBodyRetention
	}
	return c
}

// LoadConfig reads the FC_MAIL_* settings; an unreadable number or duration takes the default.
func LoadConfig(getenv func(string) string) Config {
	num := func(k string) int {
		n, err := strconv.Atoi(strings.TrimSpace(getenv(k)))
		if err != nil {
			return 0
		}
		return n
	}
	dur := func(k string) time.Duration {
		d, err := time.ParseDuration(strings.TrimSpace(getenv(k)))
		if err != nil {
			return 0
		}
		return d
	}
	c := Config{
		NonProduction:     strings.EqualFold(strings.TrimSpace(getenv("FC_MAIL_ENVIRONMENT")), "non-production"),
		SandboxCatchall:   strings.TrimSpace(getenv("FC_MAIL_SANDBOX_CATCHALL")),
		PlatformDomain:    strings.ToLower(strings.TrimSpace(getenv("FC_MAIL_PLATFORM_DOMAIN"))),
		SendInterval:      dur("FC_MAIL_SEND_INTERVAL"),
		SendBatch:         num("FC_MAIL_SEND_BATCH"),
		SendConcurrency:   num("FC_MAIL_SEND_CONCURRENCY"),
		MaxHold:           dur("FC_MAIL_MAX_HOLD"),
		SurgeMin:          int64(num("FC_MAIL_SURGE_MIN")),
		SurgeFactor:       int64(num("FC_MAIL_SURGE_FACTOR")),
		RetentionDays:     num("FC_MAIL_RETENTION_DAYS"),
		BodyRetentionDays: -1,
	}
	if v := strings.TrimSpace(getenv("FC_MAIL_BODY_RETENTION_DAYS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			c.BodyRetentionDays = n
		}
	}
	for a := range strings.SplitSeq(getenv("FC_MAIL_SANDBOX_ALLOW"), ",") {
		if a = strings.ToLower(strings.TrimSpace(a)); a != "" {
			c.SandboxAllow = append(c.SandboxAllow, a)
		}
	}
	return c.WithDefaults()
}

// SandboxAdmits reports whether a non-production environment delivers to the address (lower case).
func (c Config) SandboxAdmits(addressLower string) bool {
	_, domain, _ := strings.Cut(addressLower, "@")
	for _, a := range c.SandboxAllow {
		if a == addressLower || (strings.HasPrefix(a, "@") && a[1:] == domain) {
			return true
		}
	}
	return false
}
