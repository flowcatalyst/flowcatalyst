// Package meter is the meter aggregate (docs/metering-spec.md section 2): what an application
// counts, declared in its code and synced. A meter adds up: its value in a period is the sum of
// the quantities recorded on it. Its unit never changes once synced.
package meter

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
)

// The bounds of a meter's fields.
const (
	MaxCodeLength        = 255
	MaxNameLength        = 100
	MaxDescriptionLength = 1000
)

var (
	segmentPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	unitPattern    = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
)

// Meter is one declared meter.
type Meter struct {
	ID              string
	Code            string
	ApplicationID   string
	ApplicationCode string
	Subdomain       string
	Aggregate       string
	MeterName       string
	Name            string
	Description     *string
	Unit            string
	// Retired marks a meter its application no longer declares: kept, because entries,
	// counters, quotas and statements name it, and restored when it is declared again.
	Retired   bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

// IDStr implements usecase.HasID.
func (m Meter) IDStr() string { return m.ID }

// Segments are the four parts of a meter code.
type Segments struct{ Application, Subdomain, Aggregate, Meter string }

// ParseCode splits a meter code {application}:{subdomain}:{aggregate}:{meter}, each segment
// [a-z][a-z0-9-]*, at most MaxCodeLength characters: the grammar of an event type code.
func ParseCode(code string) (Segments, error) {
	if len(code) > MaxCodeLength {
		return Segments{}, fmt.Errorf("a meter code is at most %d characters", MaxCodeLength)
	}
	parts := strings.Split(code, ":")
	if len(parts) != 4 {
		return Segments{}, fmt.Errorf("a meter code is {application}:{subdomain}:{aggregate}:{meter}: %q", code)
	}
	for _, p := range parts {
		if !segmentPattern.MatchString(p) || len(p) > 100 {
			return Segments{}, fmt.Errorf("each segment of a meter code is [a-z][a-z0-9-]*, at most 100 characters: %q", code)
		}
	}
	return Segments{Application: parts[0], Subdomain: parts[1], Aggregate: parts[2], Meter: parts[3]}, nil
}

// ValidUnit reports whether unit is a unit label: [a-z][a-z0-9-]{0,31}.
func ValidUnit(unit string) bool { return unitPattern.MatchString(unit) }

// New builds a meter of the application with id applicationID from a code already parsed.
func New(applicationID string, seg Segments, code, name string, description *string, unit string, now time.Time) *Meter {
	return &Meter{
		ID: tsid.Generate(tsid.Meter), Code: code, ApplicationID: applicationID,
		ApplicationCode: seg.Application, Subdomain: seg.Subdomain, Aggregate: seg.Aggregate, MeterName: seg.Meter,
		Name: name, Description: description, Unit: unit, CreatedAt: now, UpdatedAt: now,
	}
}
