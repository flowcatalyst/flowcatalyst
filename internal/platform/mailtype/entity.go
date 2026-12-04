// Package mailtype is the mail type aggregate (docs/mail-spec.md section 2): a message an
// application sends, declared in its code and synced. The declared repeat window is the default;
// an operator may override it either way, and only an operator marks a type essential. Each type
// has a platform meter of its own (section 5.6), on which its deliveries are counted.
package mailtype

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/meter"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
)

// The bounds of a type's fields.
const (
	MaxCodeLength        = 255
	MaxSegmentLength     = 100
	MaxNameLength        = 100
	MaxDescriptionLength = 1000
	// MaxRepeatWindowSeconds is 24 hours (the framework contract's section 2).
	MaxRepeatWindowSeconds = 86_400
)

var segmentPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// Type is one declared mail type.
type Type struct {
	ID              string
	Code            string
	ApplicationID   string
	ApplicationCode string
	Subdomain       string
	Aggregate       string
	MessageName     string
	Name            string
	Description     *string
	// DeclaredRepeatWindowSeconds is what the application's code declares.
	DeclaredRepeatWindowSeconds int32
	// RepeatWindowSeconds is the operator's value; nil means the declared one.
	RepeatWindowSeconds *int32
	// Essential is set only by an operator: the type skips the per-recipient cap and the limits.
	Essential bool
	// MeterID is the type's platform meter (usage_meters).
	MeterID   string
	CreatedAt time.Time
	UpdatedAt time.Time

	// newMeter is the platform meter a new type is created with (written with the type, once).
	newMeter *meter.Meter
	// settingsChanged: SetSettings was called, so the repository writes the operator's settings.
	settingsChanged bool
}

// IDStr implements usecase.HasID.
func (t Type) IDStr() string { return t.ID }

// RepeatWindow is the repeat window in force: the operator's value, else the declared one. Zero
// turns repeat protection off.
func (t Type) RepeatWindow() time.Duration {
	s := t.DeclaredRepeatWindowSeconds
	if t.RepeatWindowSeconds != nil {
		s = *t.RepeatWindowSeconds
	}
	return time.Duration(s) * time.Second
}

// Segments are the four parts of a mail type code.
type Segments struct{ Application, Subdomain, Aggregate, Message string }

// ParseCode splits a mail type code {application}:{subdomain}:{aggregate}:{message}, each segment
// [a-z][a-z0-9-]* of at most 100 characters, at most 255 in all: the grammar of an event type code.
func ParseCode(code string) (Segments, error) {
	if len(code) > MaxCodeLength {
		return Segments{}, fmt.Errorf("a mail type code is at most %d characters", MaxCodeLength)
	}
	parts := strings.Split(code, ":")
	if len(parts) != 4 {
		return Segments{}, fmt.Errorf("a mail type code is {application}:{subdomain}:{aggregate}:{message}: %q", code)
	}
	for _, p := range parts {
		if !segmentPattern.MatchString(p) || len(p) > MaxSegmentLength {
			return Segments{}, fmt.Errorf("each segment of a mail type code is [a-z][a-z0-9-]*, at most %d characters: %q", MaxSegmentLength, code)
		}
	}
	return Segments{Application: parts[0], Subdomain: parts[1], Aggregate: parts[2], Message: parts[3]}, nil
}

// New builds a type of the application with id applicationID from a code already parsed, and its
// platform meter (section 5.6) under the platform application platformAppID; the repository writes
// both when it persists the type.
func New(applicationID string, seg Segments, code, name string, description *string, windowSeconds int32, platformAppID string, now time.Time) *Type {
	t := &Type{
		ID: tsid.Generate(tsid.MailType), Code: code, ApplicationID: applicationID,
		ApplicationCode: seg.Application, Subdomain: seg.Subdomain, Aggregate: seg.Aggregate, MessageName: seg.Message,
		Name: name, Description: description, DeclaredRepeatWindowSeconds: windowSeconds,
		CreatedAt: now, UpdatedAt: now,
	}
	mcode := MeterCode(seg.Application, t.ID)
	mseg, _ := meter.ParseCode(mcode) // valid by construction (TestMeterCode)
	desc := "Deliveries of the mail type " + code + " (counted when handed to a provider)"
	t.newMeter = meter.New(platformAppID, mseg, mcode, MeterName(name), &desc, MeterUnit, now)
	t.MeterID = t.newMeter.ID
	return t
}

// NewMeter is the platform meter a type made by New is created with; nil for a stored type.
func (t *Type) NewMeter() *meter.Meter { return t.newMeter }

// MeterCode is the code of the platform meter of the type with id typeID of the application
// applicationCode: platform:mail:{applicationCode}:{the id in lower case, '_' as '-'}, a valid
// meter code (each segment [a-z][a-z0-9-]*) that no two types share.
func MeterCode(applicationCode, typeID string) string {
	return "platform:mail:" + applicationCode + ":" + strings.ReplaceAll(strings.ToLower(typeID), "_", "-")
}

// MeterUnit is the unit of every mail type's meter: one delivery counted.
const MeterUnit = "delivery"

// MeterName is the name of a type's meter, shown on statements.
func MeterName(typeName string) string {
	n := "Mail: " + typeName
	if r := []rune(n); len(r) > MaxNameLength {
		n = string(r[:MaxNameLength])
	}
	return n
}

// SetSettings records an operator's settings on the type: essential, and the repeat window in
// seconds (nil returns to the declared one). The repository writes them; a sync never does.
func (t *Type) SetSettings(essential bool, repeatWindowSeconds *int32, now time.Time) {
	t.Essential, t.RepeatWindowSeconds, t.UpdatedAt = essential, repeatWindowSeconds, now
	t.settingsChanged = true
}
