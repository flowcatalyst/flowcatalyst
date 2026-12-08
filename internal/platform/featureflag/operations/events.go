// Package operations holds the FeatureFlag use cases. One file per operation.
package operations

import (
	"encoding/json"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/go-sdk/usecase"
)

const (
	FeatureFlagsSyncedType               = "platform:admin:feature-flag:synced"
	FeatureFlagUpdatedType               = "platform:admin:feature-flag:updated"
	FeatureFlagKilledType                = "platform:admin:feature-flag:killed"
	FeatureFlagClientOverrideSetType     = "platform:admin:feature-flag:client-override-set"
	FeatureFlagClientOverrideDeletedType = "platform:admin:feature-flag:client-override-deleted"
	FeatureFlagDeletedType               = "platform:admin:feature-flag:deleted"

	FeatureFlagSourceConst = "platform:admin"
)

func flagSubject(id ids.FeatureFlagID) string { return "platform.feature-flag." + string(id) }

// FeatureFlagsSynced is emitted by SyncFlags when an application syncs its
// code-declared feature flag catalogue.
type FeatureFlagsSynced struct {
	Metadata        usecase.EventMetadata
	ApplicationID   ids.ApplicationID
	ApplicationCode string
	Created         uint32
	Updated         uint32
	Orphaned        uint32
	SyncedKeys      []string
}

func (e FeatureFlagsSynced) EventID() string       { return e.Metadata.EventID }
func (e FeatureFlagsSynced) EventType() string     { return FeatureFlagsSyncedType }
func (e FeatureFlagsSynced) SpecVersion() string   { return "1.0" }
func (e FeatureFlagsSynced) Source() string        { return FeatureFlagSourceConst }
func (e FeatureFlagsSynced) Subject() string       { return "platform.feature-flags." + e.ApplicationCode }
func (e FeatureFlagsSynced) Time() time.Time       { return e.Metadata.OccurredAt }
func (e FeatureFlagsSynced) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e FeatureFlagsSynced) CorrelationID() string { return e.Metadata.CorrelationID }
func (e FeatureFlagsSynced) CausationID() string   { return e.Metadata.CausationID }
func (e FeatureFlagsSynced) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e FeatureFlagsSynced) MessageGroup() string {
	return "platform:feature-flags:" + e.ApplicationCode
}

func (e FeatureFlagsSynced) ToDataJSON() ([]byte, error) {
	keys := e.SyncedKeys
	if keys == nil {
		keys = []string{}
	}
	return json.Marshal(struct {
		ApplicationID   string   `json:"applicationId"`
		ApplicationCode string   `json:"applicationCode"`
		Created         uint32   `json:"created"`
		Updated         uint32   `json:"updated"`
		Orphaned        uint32   `json:"orphaned"`
		SyncedKeys      []string `json:"syncedKeys"`
	}{string(e.ApplicationID), e.ApplicationCode, e.Created, e.Updated, e.Orphaned, keys})
}

// FeatureFlagUpdated is emitted when an operator modifies a flag's global
// default, targeting rules, salt, or clears its master kill switch.
type FeatureFlagUpdated struct {
	Metadata        usecase.EventMetadata
	FlagID          ids.FeatureFlagID
	ApplicationID   ids.ApplicationID
	ApplicationCode string
	Key             string
	Killed          bool
	Version         int64
}

func (e FeatureFlagUpdated) EventID() string       { return e.Metadata.EventID }
func (e FeatureFlagUpdated) EventType() string     { return FeatureFlagUpdatedType }
func (e FeatureFlagUpdated) SpecVersion() string   { return "1.0" }
func (e FeatureFlagUpdated) Source() string        { return FeatureFlagSourceConst }
func (e FeatureFlagUpdated) Subject() string       { return flagSubject(e.FlagID) }
func (e FeatureFlagUpdated) Time() time.Time       { return e.Metadata.OccurredAt }
func (e FeatureFlagUpdated) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e FeatureFlagUpdated) CorrelationID() string { return e.Metadata.CorrelationID }
func (e FeatureFlagUpdated) CausationID() string   { return e.Metadata.CausationID }
func (e FeatureFlagUpdated) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e FeatureFlagUpdated) MessageGroup() string {
	return "platform:feature-flags:" + e.ApplicationCode
}

func (e FeatureFlagUpdated) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		FlagID          string `json:"flagId"`
		ApplicationID   string `json:"applicationId"`
		ApplicationCode string `json:"applicationCode"`
		Key             string `json:"key"`
		Killed          bool   `json:"killed"`
		Version         int64  `json:"version"`
	}{string(e.FlagID), string(e.ApplicationID), e.ApplicationCode, e.Key, e.Killed, e.Version})
}

// FeatureFlagKilled is emitted when an operator activates a flag's master kill switch.
type FeatureFlagKilled struct {
	Metadata        usecase.EventMetadata
	FlagID          ids.FeatureFlagID
	ApplicationID   ids.ApplicationID
	ApplicationCode string
	Key             string
	Version         int64
}

func (e FeatureFlagKilled) EventID() string       { return e.Metadata.EventID }
func (e FeatureFlagKilled) EventType() string     { return FeatureFlagKilledType }
func (e FeatureFlagKilled) SpecVersion() string   { return "1.0" }
func (e FeatureFlagKilled) Source() string        { return FeatureFlagSourceConst }
func (e FeatureFlagKilled) Subject() string       { return flagSubject(e.FlagID) }
func (e FeatureFlagKilled) Time() time.Time       { return e.Metadata.OccurredAt }
func (e FeatureFlagKilled) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e FeatureFlagKilled) CorrelationID() string { return e.Metadata.CorrelationID }
func (e FeatureFlagKilled) CausationID() string   { return e.Metadata.CausationID }
func (e FeatureFlagKilled) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e FeatureFlagKilled) MessageGroup() string {
	return "platform:feature-flags:" + e.ApplicationCode
}

func (e FeatureFlagKilled) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		FlagID          string `json:"flagId"`
		ApplicationID   string `json:"applicationId"`
		ApplicationCode string `json:"applicationCode"`
		Key             string `json:"key"`
		Version         int64  `json:"version"`
	}{string(e.FlagID), string(e.ApplicationID), e.ApplicationCode, e.Key, e.Version})
}

// FeatureFlagClientOverrideSet is emitted when a client override is created or updated.
type FeatureFlagClientOverrideSet struct {
	Metadata        usecase.EventMetadata
	OverrideID      ids.FeatureFlagOverrideID
	FlagID          ids.FeatureFlagID
	ApplicationID   ids.ApplicationID
	ApplicationCode string
	Key             string
	ClientID        ids.ClientID
	Locked          bool
	OnBehalfOf      *string
}

func (e FeatureFlagClientOverrideSet) EventID() string       { return e.Metadata.EventID }
func (e FeatureFlagClientOverrideSet) EventType() string     { return FeatureFlagClientOverrideSetType }
func (e FeatureFlagClientOverrideSet) SpecVersion() string   { return "1.0" }
func (e FeatureFlagClientOverrideSet) Source() string        { return FeatureFlagSourceConst }
func (e FeatureFlagClientOverrideSet) Subject() string       { return flagSubject(e.FlagID) }
func (e FeatureFlagClientOverrideSet) Time() time.Time       { return e.Metadata.OccurredAt }
func (e FeatureFlagClientOverrideSet) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e FeatureFlagClientOverrideSet) CorrelationID() string { return e.Metadata.CorrelationID }
func (e FeatureFlagClientOverrideSet) CausationID() string   { return e.Metadata.CausationID }
func (e FeatureFlagClientOverrideSet) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e FeatureFlagClientOverrideSet) MessageGroup() string {
	return "platform:feature-flags:" + e.ApplicationCode
}

func (e FeatureFlagClientOverrideSet) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		OverrideID      string  `json:"overrideId"`
		FlagID          string  `json:"flagId"`
		ApplicationID   string  `json:"applicationId"`
		ApplicationCode string  `json:"applicationCode"`
		Key             string  `json:"key"`
		ClientID        string  `json:"clientId"`
		Locked          bool    `json:"locked"`
		OnBehalfOf      *string `json:"onBehalfOf,omitempty"`
	}{string(e.OverrideID), string(e.FlagID), string(e.ApplicationID), e.ApplicationCode, e.Key, string(e.ClientID), e.Locked, e.OnBehalfOf})
}

// FeatureFlagClientOverrideDeleted is emitted when a client override is removed.
type FeatureFlagClientOverrideDeleted struct {
	Metadata        usecase.EventMetadata
	OverrideID      ids.FeatureFlagOverrideID
	FlagID          ids.FeatureFlagID
	ApplicationID   ids.ApplicationID
	ApplicationCode string
	Key             string
	ClientID        ids.ClientID
	OnBehalfOf      *string
}

func (e FeatureFlagClientOverrideDeleted) EventID() string { return e.Metadata.EventID }
func (e FeatureFlagClientOverrideDeleted) EventType() string {
	return FeatureFlagClientOverrideDeletedType
}
func (e FeatureFlagClientOverrideDeleted) SpecVersion() string   { return "1.0" }
func (e FeatureFlagClientOverrideDeleted) Source() string        { return FeatureFlagSourceConst }
func (e FeatureFlagClientOverrideDeleted) Subject() string       { return flagSubject(e.FlagID) }
func (e FeatureFlagClientOverrideDeleted) Time() time.Time       { return e.Metadata.OccurredAt }
func (e FeatureFlagClientOverrideDeleted) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e FeatureFlagClientOverrideDeleted) CorrelationID() string { return e.Metadata.CorrelationID }
func (e FeatureFlagClientOverrideDeleted) CausationID() string   { return e.Metadata.CausationID }
func (e FeatureFlagClientOverrideDeleted) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e FeatureFlagClientOverrideDeleted) MessageGroup() string {
	return "platform:feature-flags:" + e.ApplicationCode
}

func (e FeatureFlagClientOverrideDeleted) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		OverrideID      string  `json:"overrideId"`
		FlagID          string  `json:"flagId"`
		ApplicationID   string  `json:"applicationId"`
		ApplicationCode string  `json:"applicationCode"`
		Key             string  `json:"key"`
		ClientID        string  `json:"clientId"`
		OnBehalfOf      *string `json:"onBehalfOf,omitempty"`
	}{string(e.OverrideID), string(e.FlagID), string(e.ApplicationID), e.ApplicationCode, e.Key, string(e.ClientID), e.OnBehalfOf})
}

// FeatureFlagDeleted is emitted when an operator deletes an orphaned flag.
type FeatureFlagDeleted struct {
	Metadata        usecase.EventMetadata
	FlagID          ids.FeatureFlagID
	ApplicationID   ids.ApplicationID
	ApplicationCode string
	Key             string
}

func (e FeatureFlagDeleted) EventID() string       { return e.Metadata.EventID }
func (e FeatureFlagDeleted) EventType() string     { return FeatureFlagDeletedType }
func (e FeatureFlagDeleted) SpecVersion() string   { return "1.0" }
func (e FeatureFlagDeleted) Source() string        { return FeatureFlagSourceConst }
func (e FeatureFlagDeleted) Subject() string       { return flagSubject(e.FlagID) }
func (e FeatureFlagDeleted) Time() time.Time       { return e.Metadata.OccurredAt }
func (e FeatureFlagDeleted) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e FeatureFlagDeleted) CorrelationID() string { return e.Metadata.CorrelationID }
func (e FeatureFlagDeleted) CausationID() string   { return e.Metadata.CausationID }
func (e FeatureFlagDeleted) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e FeatureFlagDeleted) MessageGroup() string {
	return "platform:feature-flags:" + e.ApplicationCode
}

func (e FeatureFlagDeleted) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		FlagID          string `json:"flagId"`
		ApplicationID   string `json:"applicationId"`
		ApplicationCode string `json:"applicationCode"`
		Key             string `json:"key"`
	}{string(e.FlagID), string(e.ApplicationID), e.ApplicationCode, e.Key})
}
