// Package subscription binds event types to delivery targets
// (connections / endpoints).
package subscription

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
)

// Status is the subscription lifecycle state (owner's ruling 2026-12-10).
type Status string

const (
	// StatusActive: its events make jobs, and they are delivered.
	StatusActive Status = "ACTIVE"
	// StatusPaused holds: its events still make jobs, which wait PENDING
	// until the subscription is resumed (as for a paused connection).
	StatusPaused Status = "PAUSED"
	// StatusDisabled is off: its events make no jobs. Jobs already PENDING
	// for it are held, not deleted; missed events can be replayed after it
	// is enabled.
	StatusDisabled Status = "DISABLED"
)

// MakesJobs reports whether events matching a subscription in this status
// make dispatch jobs: ACTIVE and PAUSED do (PAUSED holds them), DISABLED
// does not.
func (s Status) MakesJobs() bool {
	switch s {
	case StatusActive, StatusPaused:
		return true
	case StatusDisabled:
		return false
	}
	return false
}

// ErrDisabled refuses resuming a DISABLED subscription: it is turned back on
// with Enable, not Resume.
var ErrDisabled = errors.New("the subscription is disabled; enable it instead")

// ErrPaused refuses enabling a PAUSED subscription: it is released with
// Resume, not Enable.
var ErrPaused = errors.New("the subscription is paused; resume it instead")

// ParseStatus parses a stored status value. Returns ok=false for anything
// other than ACTIVE, PAUSED or DISABLED — callers MUST reject on ok=false rather than
// coerce an unrecognised value to ACTIVE (X-06: a loud read error, never a
// silent default). Follows the (T, bool) shape of common.ParseOutboxItemType.
func ParseStatus(s string) (Status, bool) {
	switch Status(s) {
	case StatusActive, StatusPaused, StatusDisabled:
		return Status(s), true
	default:
		return "", false
	}
}

// Source identifies where the subscription was authored.
type Source string

const (
	SourceCode Source = "CODE"
	SourceAPI  Source = "API"
	SourceUI   Source = "UI"
	// SourceFunction marks a subscription materialised by a function
	// promote (docs/function-runner-plan.md §8.5, work package 8):
	// FunctionID is set, and SDK sync (sdksync) must never touch these rows
	// — see sdksync's guard.
	SourceFunction Source = "FUNCTION"
)

// ParseSource parses a stored source value. Returns ok=false for anything
// other than CODE, API, UI, or FUNCTION — callers MUST reject on ok=false
// rather than coerce an unrecognised value to UI (X-06: a loud read error,
// never a silent default). Follows the (T, bool) shape of
// common.ParseOutboxItemType.
func ParseSource(s string) (Source, bool) {
	switch Source(s) {
	case SourceCode, SourceAPI, SourceUI, SourceFunction:
		return Source(s), true
	default:
		return "", false
	}
}

// EventTypeBinding maps an event-type pattern (with wildcards) to this
// subscription. Stored in msg_subscription_event_types.
//
// Filter is wire input only, and only an empty one is accepted
// (CheckBindingFilter). A per-binding filter was carried by the API and the
// SDK sync but never defined — no syntax was ever specified (SDK tests used
// both "subject like 'orders.%'" and "$.data.kind == 'x'"), no column stores
// it and the fan-out never evaluated it — so a filter that was sent was
// silently dropped and every event of the type was delivered. Refusing it
// says so instead (owner ruling 2026-11-09). It is never stored or echoed.
type EventTypeBinding struct {
	EventTypeID   *string `json:"eventTypeId,omitempty"`
	EventTypeCode string  `json:"eventTypeCode"`
	SpecVersion   *string `json:"specVersion,omitempty"`
	Filter        *string `json:"filter,omitempty"`
}

// CheckBindingFilter refuses a non-blank event-type binding filter (see
// EventTypeBinding). Absent, null or blank is accepted.
func CheckBindingFilter(filter *string) error {
	if filter == nil || strings.TrimSpace(*filter) == "" {
		return nil
	}
	return errFilterNotSupported
}

var errFilterNotSupported = errors.New("event-type filters are not supported: a binding receives every event of its " +
	"type; remove the filter (it was never applied)")

// CheckBindingFilters applies CheckBindingFilter to every binding and clears
// the (blank) filters, so nothing carries one past validation.
func CheckBindingFilters(bindings []EventTypeBinding) error {
	for i := range bindings {
		if err := CheckBindingFilter(bindings[i].Filter); err != nil {
			return fmt.Errorf("event type %q: %w", bindings[i].EventTypeCode, err)
		}
		bindings[i].Filter = nil
	}
	return nil
}

// NewEventTypeBinding builds an EventTypeBinding.
func NewEventTypeBinding(code string) EventTypeBinding {
	return EventTypeBinding{EventTypeCode: code}
}

// Matches reports whether the binding's pattern matches the given event-type code.
// Patterns are colon-separated; `*` matches any single segment.
func (b EventTypeBinding) Matches(eventTypeCode string) bool {
	patternParts := strings.Split(b.EventTypeCode, ":")
	eventParts := strings.Split(eventTypeCode, ":")
	if len(patternParts) != len(eventParts) {
		return false
	}
	for i, p := range patternParts {
		if p != "*" && p != eventParts[i] {
			return false
		}
	}
	return true
}

// ConfigEntry is a key/value pair stored in msg_subscription_custom_configs.
type ConfigEntry struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Subscription is the aggregate root.
type Subscription struct {
	ID               string              `json:"id"`
	Code             string              `json:"code"`
	ApplicationCode  *string             `json:"applicationCode,omitempty"`
	Name             string              `json:"name"`
	Description      *string             `json:"description,omitempty"`
	ClientID         *ids.ClientID       `json:"clientId,omitempty"`
	ClientIdentifier *string             `json:"clientIdentifier,omitempty"`
	ClientScoped     bool                `json:"clientScoped"`
	EventTypes       []EventTypeBinding  `json:"eventTypes"`
	ConnectionID     *string             `json:"connectionId,omitempty"`
	Endpoint         string              `json:"endpoint"`
	Queue            *string             `json:"queue,omitempty"`
	CustomConfig     []ConfigEntry       `json:"customConfig"`
	Source           Source              `json:"source"`
	Status           Status              `json:"status"`
	MaxAgeSeconds    int32               `json:"maxAgeSeconds"`
	DispatchPoolID   *string             `json:"dispatchPoolId,omitempty"`
	DispatchPoolCode *string             `json:"dispatchPoolCode,omitempty"`
	DelaySeconds     int32               `json:"delaySeconds"`
	Sequence         int32               `json:"sequence"`
	Mode             common.DispatchMode `json:"mode"`
	TimeoutSeconds   int32               `json:"timeoutSeconds"`
	MaxRetries       int32               `json:"maxRetries"`
	ServiceAccountID *string             `json:"serviceAccountId,omitempty"`
	DataOnly         bool                `json:"dataOnly"`
	// FunctionID is set only for Source == SourceFunction: the owning
	// function (docs/function-runner-plan.md §8.5). Nil for every other
	// source.
	FunctionID *string   `json:"functionId,omitempty"`
	CreatedBy  *string   `json:"createdBy,omitempty"`
	CreatedAt  time.Time `json:"createdAt"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

// IDStr satisfies usecase.HasID.
func (s Subscription) IDStr() string { return s.ID }

// New constructs a Subscription with platform defaults.
func New(code, name, endpoint string) *Subscription {
	now := time.Now().UTC()
	return &Subscription{
		ID:             tsid.Generate(tsid.Subscription),
		Code:           code,
		Name:           name,
		Endpoint:       endpoint,
		EventTypes:     []EventTypeBinding{},
		CustomConfig:   []ConfigEntry{},
		Source:         SourceUI,
		Status:         StatusActive,
		MaxAgeSeconds:  86400,
		DelaySeconds:   0,
		Sequence:       99,
		Mode:           common.DefaultDispatchMode,
		TimeoutSeconds: 30,
		MaxRetries:     3,
		// The envelope is the documented default (docs/published/20-messaging-
		// and-delivery.md: "The envelope (the default, dataOnly false)"), and
		// what an SDK sync that leaves dataOnly out has always produced. A
		// create through the API or the console used to default to data-only
		// instead (owner ruling 2026-11-09: one default; new subscriptions only).
		DataOnly:  false,
		CreatedAt: now,
		UpdatedAt: now,
	}
}

// Pause holds the subscription's jobs: status PAUSED, from any status (a
// DISABLED subscription paused starts making jobs again, held).
func (s *Subscription) Pause() {
	s.Status = StatusPaused
	s.UpdatedAt = time.Now().UTC()
}

// Resume releases a hold: PAUSED (or already ACTIVE) becomes ACTIVE. A
// DISABLED subscription is refused with ErrDisabled.
func (s *Subscription) Resume() error {
	if s.Status == StatusDisabled {
		return ErrDisabled
	}
	s.Status = StatusActive
	s.UpdatedAt = time.Now().UTC()
	return nil
}

// Disable turns the subscription off: status DISABLED, from any status.
func (s *Subscription) Disable() {
	s.Status = StatusDisabled
	s.UpdatedAt = time.Now().UTC()
}

// Enable turns a DISABLED (or already ACTIVE) subscription on. A PAUSED one
// is refused with ErrPaused.
func (s *Subscription) Enable() error {
	if s.Status == StatusPaused {
		return ErrPaused
	}
	s.Status = StatusActive
	s.UpdatedAt = time.Now().UTC()
	return nil
}

// MatchesEventType reports whether any binding matches.
func (s *Subscription) MatchesEventType(eventTypeCode string) bool {
	for _, b := range s.EventTypes {
		if b.Matches(eventTypeCode) {
			return true
		}
	}
	return false
}

// MatchesClient reports whether the subscription accepts events from this client.
func (s *Subscription) MatchesClient(eventClientID *string) bool {
	if s.ClientID == nil {
		return true
	}
	if eventClientID == nil {
		return false
	}
	return string(*s.ClientID) == *eventClientID
}
