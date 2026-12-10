package operations

import (
	"encoding/json"
	"time"

	"github.com/flowcatalyst/go-sdk/usecase"
)

const (
	ConnectionCreatedType = "platform:admin:connection:created"
	ConnectionUpdatedType = "platform:admin:connection:updated"
	ConnectionDeletedType = "platform:admin:connection:deleted"
	ConnectionsSyncedType = "platform:admin:connection:synced"
	// The status changes (owner's ruling 2026-12-10): pause holds the
	// connection's jobs, activate releases them, disable turns it off (its
	// subscriptions make no jobs and a new direct job is refused), enable
	// turns it back on.
	ConnectionPausedType    = "platform:admin:connection:paused"
	ConnectionActivatedType = "platform:admin:connection:activated"
	ConnectionDisabledType  = "platform:admin:connection:disabled"
	ConnectionEnabledType   = "platform:admin:connection:enabled"
	Source                  = "platform:admin"
)

func subjectFor(id string) string { return "platform.connection." + id }
func groupFor(id string) string   { return "platform:connection:" + id }

// ConnectionCreated event.
type ConnectionCreated struct {
	Metadata     usecase.EventMetadata
	ConnectionID string
	Code         string
	Name         string
}

func (e ConnectionCreated) EventID() string       { return e.Metadata.EventID }
func (e ConnectionCreated) EventType() string     { return ConnectionCreatedType }
func (e ConnectionCreated) SpecVersion() string   { return "1.0" }
func (e ConnectionCreated) Source() string        { return Source }
func (e ConnectionCreated) Subject() string       { return subjectFor(e.ConnectionID) }
func (e ConnectionCreated) Time() time.Time       { return e.Metadata.OccurredAt }
func (e ConnectionCreated) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e ConnectionCreated) CorrelationID() string { return e.Metadata.CorrelationID }
func (e ConnectionCreated) CausationID() string   { return e.Metadata.CausationID }
func (e ConnectionCreated) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e ConnectionCreated) MessageGroup() string  { return groupFor(e.ConnectionID) }
func (e ConnectionCreated) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		ConnectionID string `json:"connectionId"`
		Code         string `json:"code"`
		Name         string `json:"name"`
	}{e.ConnectionID, e.Code, e.Name})
}

// ConnectionUpdated event.
type ConnectionUpdated struct {
	Metadata     usecase.EventMetadata
	ConnectionID string
	Name         string
}

func (e ConnectionUpdated) EventID() string       { return e.Metadata.EventID }
func (e ConnectionUpdated) EventType() string     { return ConnectionUpdatedType }
func (e ConnectionUpdated) SpecVersion() string   { return "1.0" }
func (e ConnectionUpdated) Source() string        { return Source }
func (e ConnectionUpdated) Subject() string       { return subjectFor(e.ConnectionID) }
func (e ConnectionUpdated) Time() time.Time       { return e.Metadata.OccurredAt }
func (e ConnectionUpdated) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e ConnectionUpdated) CorrelationID() string { return e.Metadata.CorrelationID }
func (e ConnectionUpdated) CausationID() string   { return e.Metadata.CausationID }
func (e ConnectionUpdated) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e ConnectionUpdated) MessageGroup() string  { return groupFor(e.ConnectionID) }
func (e ConnectionUpdated) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		ConnectionID string `json:"connectionId"`
		Name         string `json:"name"`
	}{e.ConnectionID, e.Name})
}

// ConnectionDeleted event.
type ConnectionDeleted struct {
	Metadata     usecase.EventMetadata
	ConnectionID string
	Code         string
}

func (e ConnectionDeleted) EventID() string       { return e.Metadata.EventID }
func (e ConnectionDeleted) EventType() string     { return ConnectionDeletedType }
func (e ConnectionDeleted) SpecVersion() string   { return "1.0" }
func (e ConnectionDeleted) Source() string        { return Source }
func (e ConnectionDeleted) Subject() string       { return subjectFor(e.ConnectionID) }
func (e ConnectionDeleted) Time() time.Time       { return e.Metadata.OccurredAt }
func (e ConnectionDeleted) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e ConnectionDeleted) CorrelationID() string { return e.Metadata.CorrelationID }
func (e ConnectionDeleted) CausationID() string   { return e.Metadata.CausationID }
func (e ConnectionDeleted) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e ConnectionDeleted) MessageGroup() string  { return groupFor(e.ConnectionID) }
func (e ConnectionDeleted) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		ConnectionID string `json:"connectionId"`
		Code         string `json:"code"`
	}{e.ConnectionID, e.Code})
}

// ConnectionsSynced is the rollup emitted by the SDK app-scoped connection
// sync (SyncConnections). Shaped like subscription.SubscriptionsSynced, plus
// ClientID: unlike the subscription sync (application-scoped only), a
// connection sync is also scoped to one client (2026-09-21 ruling) — a nil
// ClientID synced the application's shared, client-less connections.
type ConnectionsSynced struct {
	Metadata        usecase.EventMetadata
	ApplicationCode string
	ClientID        *string
	Created         uint32
	Updated         uint32
	Deleted         uint32
	SyncedCodes     []string
}

func (e ConnectionsSynced) EventID() string       { return e.Metadata.EventID }
func (e ConnectionsSynced) EventType() string     { return ConnectionsSyncedType }
func (e ConnectionsSynced) SpecVersion() string   { return "1.0" }
func (e ConnectionsSynced) Source() string        { return Source }
func (e ConnectionsSynced) Subject() string       { return "platform.connections." + e.ApplicationCode }
func (e ConnectionsSynced) Time() time.Time       { return e.Metadata.OccurredAt }
func (e ConnectionsSynced) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e ConnectionsSynced) CorrelationID() string { return e.Metadata.CorrelationID }
func (e ConnectionsSynced) CausationID() string   { return e.Metadata.CausationID }
func (e ConnectionsSynced) ExecutionID() string   { return e.Metadata.ExecutionID }

// MessageGroup: per-application rollup group, mirroring
// SubscriptionsSynced (X-08 / docs/owner-rulings-todo.md #28) — falling back
// to the bare aggregate group when there's genuinely no application in scope.
func (e ConnectionsSynced) MessageGroup() string {
	if e.ApplicationCode == "" {
		return "platform:connections"
	}
	return "platform:connections:" + e.ApplicationCode
}

func (e ConnectionsSynced) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		ApplicationCode string   `json:"applicationCode"`
		ClientID        *string  `json:"clientId,omitempty"`
		Created         uint32   `json:"created"`
		Updated         uint32   `json:"updated"`
		Deleted         uint32   `json:"deleted"`
		SyncedCodes     []string `json:"syncedCodes"`
	}{e.ApplicationCode, e.ClientID, e.Created, e.Updated, e.Deleted, e.SyncedCodes})
}

// ConnectionPaused is emitted when a connection is paused: its jobs are still made
// and are held PENDING until it is activated.
type ConnectionPaused struct {
	Metadata     usecase.EventMetadata
	ConnectionID string
}

func (e ConnectionPaused) EventID() string       { return e.Metadata.EventID }
func (e ConnectionPaused) EventType() string     { return ConnectionPausedType }
func (e ConnectionPaused) SpecVersion() string   { return "1.0" }
func (e ConnectionPaused) Source() string        { return Source }
func (e ConnectionPaused) Subject() string       { return subjectFor(e.ConnectionID) }
func (e ConnectionPaused) Time() time.Time       { return e.Metadata.OccurredAt }
func (e ConnectionPaused) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e ConnectionPaused) CorrelationID() string { return e.Metadata.CorrelationID }
func (e ConnectionPaused) CausationID() string   { return e.Metadata.CausationID }
func (e ConnectionPaused) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e ConnectionPaused) MessageGroup() string  { return groupFor(e.ConnectionID) }
func (e ConnectionPaused) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		ConnectionID string `json:"connectionId"`
	}{e.ConnectionID})
}

// ConnectionActivated is emitted when a paused connection is activated: its held
// jobs are released.
type ConnectionActivated struct {
	Metadata     usecase.EventMetadata
	ConnectionID string
}

func (e ConnectionActivated) EventID() string       { return e.Metadata.EventID }
func (e ConnectionActivated) EventType() string     { return ConnectionActivatedType }
func (e ConnectionActivated) SpecVersion() string   { return "1.0" }
func (e ConnectionActivated) Source() string        { return Source }
func (e ConnectionActivated) Subject() string       { return subjectFor(e.ConnectionID) }
func (e ConnectionActivated) Time() time.Time       { return e.Metadata.OccurredAt }
func (e ConnectionActivated) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e ConnectionActivated) CorrelationID() string { return e.Metadata.CorrelationID }
func (e ConnectionActivated) CausationID() string   { return e.Metadata.CausationID }
func (e ConnectionActivated) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e ConnectionActivated) MessageGroup() string  { return groupFor(e.ConnectionID) }
func (e ConnectionActivated) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		ConnectionID string `json:"connectionId"`
	}{e.ConnectionID})
}

// ConnectionDisabled is emitted when a connection is disabled: its subscriptions make no
// jobs and a new direct job naming it is refused; jobs already pending stay
// held.
type ConnectionDisabled struct {
	Metadata     usecase.EventMetadata
	ConnectionID string
}

func (e ConnectionDisabled) EventID() string       { return e.Metadata.EventID }
func (e ConnectionDisabled) EventType() string     { return ConnectionDisabledType }
func (e ConnectionDisabled) SpecVersion() string   { return "1.0" }
func (e ConnectionDisabled) Source() string        { return Source }
func (e ConnectionDisabled) Subject() string       { return subjectFor(e.ConnectionID) }
func (e ConnectionDisabled) Time() time.Time       { return e.Metadata.OccurredAt }
func (e ConnectionDisabled) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e ConnectionDisabled) CorrelationID() string { return e.Metadata.CorrelationID }
func (e ConnectionDisabled) CausationID() string   { return e.Metadata.CausationID }
func (e ConnectionDisabled) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e ConnectionDisabled) MessageGroup() string  { return groupFor(e.ConnectionID) }
func (e ConnectionDisabled) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		ConnectionID string `json:"connectionId"`
	}{e.ConnectionID})
}

// ConnectionEnabled is emitted when a disabled connection is enabled again.
type ConnectionEnabled struct {
	Metadata     usecase.EventMetadata
	ConnectionID string
}

func (e ConnectionEnabled) EventID() string       { return e.Metadata.EventID }
func (e ConnectionEnabled) EventType() string     { return ConnectionEnabledType }
func (e ConnectionEnabled) SpecVersion() string   { return "1.0" }
func (e ConnectionEnabled) Source() string        { return Source }
func (e ConnectionEnabled) Subject() string       { return subjectFor(e.ConnectionID) }
func (e ConnectionEnabled) Time() time.Time       { return e.Metadata.OccurredAt }
func (e ConnectionEnabled) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e ConnectionEnabled) CorrelationID() string { return e.Metadata.CorrelationID }
func (e ConnectionEnabled) CausationID() string   { return e.Metadata.CausationID }
func (e ConnectionEnabled) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e ConnectionEnabled) MessageGroup() string  { return groupFor(e.ConnectionID) }
func (e ConnectionEnabled) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		ConnectionID string `json:"connectionId"`
	}{e.ConnectionID})
}
