package operations

import (
	"encoding/json"
	"time"

	"github.com/flowcatalyst/go-sdk/usecase"
)

const (
	SubscriptionCreatedType = "platform:admin:subscription:created"
	SubscriptionUpdatedType = "platform:admin:subscription:updated"
	SubscriptionDeletedType = "platform:admin:subscription:deleted"
	SubscriptionPausedType  = "platform:admin:subscription:paused"
	SubscriptionResumedType = "platform:admin:subscription:resumed"
	// SubscriptionDisabledType / SubscriptionEnabledType: turned off (no
	// jobs are made) and back on (owner's ruling 2026-12-10).
	SubscriptionDisabledType = "platform:admin:subscription:disabled"
	SubscriptionEnabledType  = "platform:admin:subscription:enabled"
	SubscriptionsSyncedType  = "platform:admin:subscription:synced"
	Source                   = "platform:admin"
)

const (
	SubscriptionReplayRequestedType = "platform:admin:subscription:replay-requested"
	SubscriptionReplayCancelledType = "platform:admin:subscription:replay-cancelled"
)

func subjectFor(id string) string { return "platform.subscription." + id }
func groupFor(id string) string   { return "platform:subscription:" + id }

// SubscriptionCreated is emitted on create.
type SubscriptionCreated struct {
	Metadata       usecase.EventMetadata
	SubscriptionID string
	Code           string
	Name           string
}

func (e SubscriptionCreated) EventID() string       { return e.Metadata.EventID }
func (e SubscriptionCreated) EventType() string     { return SubscriptionCreatedType }
func (e SubscriptionCreated) SpecVersion() string   { return "1.0" }
func (e SubscriptionCreated) Source() string        { return Source }
func (e SubscriptionCreated) Subject() string       { return subjectFor(e.SubscriptionID) }
func (e SubscriptionCreated) Time() time.Time       { return e.Metadata.OccurredAt }
func (e SubscriptionCreated) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e SubscriptionCreated) CorrelationID() string { return e.Metadata.CorrelationID }
func (e SubscriptionCreated) CausationID() string   { return e.Metadata.CausationID }
func (e SubscriptionCreated) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e SubscriptionCreated) MessageGroup() string  { return groupFor(e.SubscriptionID) }
func (e SubscriptionCreated) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		SubscriptionID string `json:"subscriptionId"`
		Code           string `json:"code"`
		Name           string `json:"name"`
	}{e.SubscriptionID, e.Code, e.Name})
}

// SubscriptionUpdated emitted on update.
type SubscriptionUpdated struct {
	Metadata       usecase.EventMetadata
	SubscriptionID string
	Name           string
}

func (e SubscriptionUpdated) EventID() string       { return e.Metadata.EventID }
func (e SubscriptionUpdated) EventType() string     { return SubscriptionUpdatedType }
func (e SubscriptionUpdated) SpecVersion() string   { return "1.0" }
func (e SubscriptionUpdated) Source() string        { return Source }
func (e SubscriptionUpdated) Subject() string       { return subjectFor(e.SubscriptionID) }
func (e SubscriptionUpdated) Time() time.Time       { return e.Metadata.OccurredAt }
func (e SubscriptionUpdated) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e SubscriptionUpdated) CorrelationID() string { return e.Metadata.CorrelationID }
func (e SubscriptionUpdated) CausationID() string   { return e.Metadata.CausationID }
func (e SubscriptionUpdated) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e SubscriptionUpdated) MessageGroup() string  { return groupFor(e.SubscriptionID) }
func (e SubscriptionUpdated) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		SubscriptionID string `json:"subscriptionId"`
		Name           string `json:"name"`
	}{e.SubscriptionID, e.Name})
}

// SubscriptionDeleted emitted on delete.
type SubscriptionDeleted struct {
	Metadata       usecase.EventMetadata
	SubscriptionID string
	Code           string
}

func (e SubscriptionDeleted) EventID() string       { return e.Metadata.EventID }
func (e SubscriptionDeleted) EventType() string     { return SubscriptionDeletedType }
func (e SubscriptionDeleted) SpecVersion() string   { return "1.0" }
func (e SubscriptionDeleted) Source() string        { return Source }
func (e SubscriptionDeleted) Subject() string       { return subjectFor(e.SubscriptionID) }
func (e SubscriptionDeleted) Time() time.Time       { return e.Metadata.OccurredAt }
func (e SubscriptionDeleted) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e SubscriptionDeleted) CorrelationID() string { return e.Metadata.CorrelationID }
func (e SubscriptionDeleted) CausationID() string   { return e.Metadata.CausationID }
func (e SubscriptionDeleted) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e SubscriptionDeleted) MessageGroup() string  { return groupFor(e.SubscriptionID) }
func (e SubscriptionDeleted) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		SubscriptionID string `json:"subscriptionId"`
		Code           string `json:"code"`
	}{e.SubscriptionID, e.Code})
}

// SubscriptionPaused is emitted when a subscription is paused: its jobs are
// still made and are held PENDING until it is resumed.
type SubscriptionPaused struct {
	Metadata       usecase.EventMetadata
	SubscriptionID string
}

func (e SubscriptionPaused) EventID() string       { return e.Metadata.EventID }
func (e SubscriptionPaused) EventType() string     { return SubscriptionPausedType }
func (e SubscriptionPaused) SpecVersion() string   { return "1.0" }
func (e SubscriptionPaused) Source() string        { return Source }
func (e SubscriptionPaused) Subject() string       { return subjectFor(e.SubscriptionID) }
func (e SubscriptionPaused) Time() time.Time       { return e.Metadata.OccurredAt }
func (e SubscriptionPaused) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e SubscriptionPaused) CorrelationID() string { return e.Metadata.CorrelationID }
func (e SubscriptionPaused) CausationID() string   { return e.Metadata.CausationID }
func (e SubscriptionPaused) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e SubscriptionPaused) MessageGroup() string  { return groupFor(e.SubscriptionID) }
func (e SubscriptionPaused) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		SubscriptionID string `json:"subscriptionId"`
	}{e.SubscriptionID})
}

// SubscriptionResumed is emitted when a paused subscription is resumed: its
// held jobs are released.
type SubscriptionResumed struct {
	Metadata       usecase.EventMetadata
	SubscriptionID string
}

func (e SubscriptionResumed) EventID() string       { return e.Metadata.EventID }
func (e SubscriptionResumed) EventType() string     { return SubscriptionResumedType }
func (e SubscriptionResumed) SpecVersion() string   { return "1.0" }
func (e SubscriptionResumed) Source() string        { return Source }
func (e SubscriptionResumed) Subject() string       { return subjectFor(e.SubscriptionID) }
func (e SubscriptionResumed) Time() time.Time       { return e.Metadata.OccurredAt }
func (e SubscriptionResumed) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e SubscriptionResumed) CorrelationID() string { return e.Metadata.CorrelationID }
func (e SubscriptionResumed) CausationID() string   { return e.Metadata.CausationID }
func (e SubscriptionResumed) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e SubscriptionResumed) MessageGroup() string  { return groupFor(e.SubscriptionID) }
func (e SubscriptionResumed) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		SubscriptionID string `json:"subscriptionId"`
	}{e.SubscriptionID})
}

// SubscriptionsSynced is the rollup emitted by the SDK app-scoped
// subscription sync (SyncSubscriptions). ClientID mirrors
// connection.ConnectionsSynced's: unlike ApplicationCode (always present, a
// subscription sync is always application-scoped), a nil ClientID means the
// sync targeted the application's global, client-less subscriptions.
type SubscriptionsSynced struct {
	Metadata        usecase.EventMetadata
	ApplicationCode string
	ClientID        *string
	Created         uint32
	Updated         uint32
	Deleted         uint32
	SyncedCodes     []string
}

func (e SubscriptionsSynced) EventID() string       { return e.Metadata.EventID }
func (e SubscriptionsSynced) EventType() string     { return SubscriptionsSyncedType }
func (e SubscriptionsSynced) SpecVersion() string   { return "1.0" }
func (e SubscriptionsSynced) Source() string        { return Source }
func (e SubscriptionsSynced) Subject() string       { return "platform.subscriptions." + e.ApplicationCode }
func (e SubscriptionsSynced) Time() time.Time       { return e.Metadata.OccurredAt }
func (e SubscriptionsSynced) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e SubscriptionsSynced) CorrelationID() string { return e.Metadata.CorrelationID }
func (e SubscriptionsSynced) CausationID() string   { return e.Metadata.CausationID }
func (e SubscriptionsSynced) ExecutionID() string   { return e.Metadata.ExecutionID }

// MessageGroup: X-08 (docs/owner-rulings-todo.md #28) — per-application
// rollup group, falling back to the bare aggregate group when there's
// genuinely no application in scope.
func (e SubscriptionsSynced) MessageGroup() string {
	if e.ApplicationCode == "" {
		return "platform:subscriptions"
	}
	return "platform:subscriptions:" + e.ApplicationCode
}

func (e SubscriptionsSynced) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		ApplicationCode string   `json:"applicationCode"`
		ClientID        *string  `json:"clientId,omitempty"`
		Created         uint32   `json:"created"`
		Updated         uint32   `json:"updated"`
		Deleted         uint32   `json:"deleted"`
		SyncedCodes     []string `json:"syncedCodes"`
	}{e.ApplicationCode, e.ClientID, e.Created, e.Updated, e.Deleted, e.SyncedCodes})
}

// SubscriptionReplayRequested is emitted when an operator requests a replay of
// the events a subscription missed since From.
type SubscriptionReplayRequested struct {
	Metadata       usecase.EventMetadata
	SubscriptionID string
	ReplayID       string
	From           time.Time
}

func (e SubscriptionReplayRequested) EventID() string       { return e.Metadata.EventID }
func (e SubscriptionReplayRequested) EventType() string     { return SubscriptionReplayRequestedType }
func (e SubscriptionReplayRequested) SpecVersion() string   { return "1.0" }
func (e SubscriptionReplayRequested) Source() string        { return Source }
func (e SubscriptionReplayRequested) Subject() string       { return subjectFor(e.SubscriptionID) }
func (e SubscriptionReplayRequested) Time() time.Time       { return e.Metadata.OccurredAt }
func (e SubscriptionReplayRequested) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e SubscriptionReplayRequested) CorrelationID() string { return e.Metadata.CorrelationID }
func (e SubscriptionReplayRequested) CausationID() string   { return e.Metadata.CausationID }
func (e SubscriptionReplayRequested) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e SubscriptionReplayRequested) MessageGroup() string  { return groupFor(e.SubscriptionID) }
func (e SubscriptionReplayRequested) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		SubscriptionID string    `json:"subscriptionId"`
		ReplayID       string    `json:"replayId"`
		From           time.Time `json:"from"`
	}{e.SubscriptionID, e.ReplayID, e.From})
}

// SubscriptionReplayCancelled is emitted when an operator cancels a pending or
// running replay.
type SubscriptionReplayCancelled struct {
	Metadata       usecase.EventMetadata
	SubscriptionID string
	ReplayID       string
}

func (e SubscriptionReplayCancelled) EventID() string       { return e.Metadata.EventID }
func (e SubscriptionReplayCancelled) EventType() string     { return SubscriptionReplayCancelledType }
func (e SubscriptionReplayCancelled) SpecVersion() string   { return "1.0" }
func (e SubscriptionReplayCancelled) Source() string        { return Source }
func (e SubscriptionReplayCancelled) Subject() string       { return subjectFor(e.SubscriptionID) }
func (e SubscriptionReplayCancelled) Time() time.Time       { return e.Metadata.OccurredAt }
func (e SubscriptionReplayCancelled) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e SubscriptionReplayCancelled) CorrelationID() string { return e.Metadata.CorrelationID }
func (e SubscriptionReplayCancelled) CausationID() string   { return e.Metadata.CausationID }
func (e SubscriptionReplayCancelled) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e SubscriptionReplayCancelled) MessageGroup() string  { return groupFor(e.SubscriptionID) }
func (e SubscriptionReplayCancelled) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		SubscriptionID string `json:"subscriptionId"`
		ReplayID       string `json:"replayId"`
	}{e.SubscriptionID, e.ReplayID})
}

// SubscriptionDisabled is emitted when a subscription is disabled: its events make no
// jobs until it is enabled; jobs already pending stay held.
type SubscriptionDisabled struct {
	Metadata       usecase.EventMetadata
	SubscriptionID string
}

func (e SubscriptionDisabled) EventID() string       { return e.Metadata.EventID }
func (e SubscriptionDisabled) EventType() string     { return SubscriptionDisabledType }
func (e SubscriptionDisabled) SpecVersion() string   { return "1.0" }
func (e SubscriptionDisabled) Source() string        { return Source }
func (e SubscriptionDisabled) Subject() string       { return subjectFor(e.SubscriptionID) }
func (e SubscriptionDisabled) Time() time.Time       { return e.Metadata.OccurredAt }
func (e SubscriptionDisabled) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e SubscriptionDisabled) CorrelationID() string { return e.Metadata.CorrelationID }
func (e SubscriptionDisabled) CausationID() string   { return e.Metadata.CausationID }
func (e SubscriptionDisabled) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e SubscriptionDisabled) MessageGroup() string  { return groupFor(e.SubscriptionID) }
func (e SubscriptionDisabled) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		SubscriptionID string `json:"subscriptionId"`
	}{e.SubscriptionID})
}

// SubscriptionEnabled is emitted when a disabled subscription is enabled again.
type SubscriptionEnabled struct {
	Metadata       usecase.EventMetadata
	SubscriptionID string
}

func (e SubscriptionEnabled) EventID() string       { return e.Metadata.EventID }
func (e SubscriptionEnabled) EventType() string     { return SubscriptionEnabledType }
func (e SubscriptionEnabled) SpecVersion() string   { return "1.0" }
func (e SubscriptionEnabled) Source() string        { return Source }
func (e SubscriptionEnabled) Subject() string       { return subjectFor(e.SubscriptionID) }
func (e SubscriptionEnabled) Time() time.Time       { return e.Metadata.OccurredAt }
func (e SubscriptionEnabled) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e SubscriptionEnabled) CorrelationID() string { return e.Metadata.CorrelationID }
func (e SubscriptionEnabled) CausationID() string   { return e.Metadata.CausationID }
func (e SubscriptionEnabled) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e SubscriptionEnabled) MessageGroup() string  { return groupFor(e.SubscriptionID) }
func (e SubscriptionEnabled) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		SubscriptionID string `json:"subscriptionId"`
	}{e.SubscriptionID})
}
