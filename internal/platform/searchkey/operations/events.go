// Package operations holds the searchable key use cases.
package operations

import (
	"encoding/json"
	"time"

	"github.com/flowcatalyst/go-sdk/usecase"
)

const (
	KeyDeclaredType = "platform:admin:searchable-key:declared"
	KeyRemovedType  = "platform:admin:searchable-key:removed"
	Source          = "platform:admin"
)

func subjectFor(app, key string) string { return "platform.searchablekey." + app + "." + key }
func groupFor(app string) string        { return "platform:searchablekey:" + app }

// KeyDeclared records a key an application made searchable.
type KeyDeclared struct {
	Metadata        usecase.EventMetadata
	ApplicationCode string
	Key             string
}

func (e KeyDeclared) EventID() string       { return e.Metadata.EventID }
func (e KeyDeclared) EventType() string     { return KeyDeclaredType }
func (e KeyDeclared) SpecVersion() string   { return "1.0" }
func (e KeyDeclared) Source() string        { return Source }
func (e KeyDeclared) Subject() string       { return subjectFor(e.ApplicationCode, e.Key) }
func (e KeyDeclared) Time() time.Time       { return e.Metadata.OccurredAt }
func (e KeyDeclared) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e KeyDeclared) CorrelationID() string { return e.Metadata.CorrelationID }
func (e KeyDeclared) CausationID() string   { return e.Metadata.CausationID }
func (e KeyDeclared) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e KeyDeclared) MessageGroup() string  { return groupFor(e.ApplicationCode) }
func (e KeyDeclared) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		ApplicationCode string `json:"applicationCode"`
		Key             string `json:"key"`
	}{e.ApplicationCode, e.Key})
}

// KeyRemoved records a key an application stopped indexing.
type KeyRemoved struct {
	Metadata        usecase.EventMetadata
	ApplicationCode string
	Key             string
}

func (e KeyRemoved) EventID() string       { return e.Metadata.EventID }
func (e KeyRemoved) EventType() string     { return KeyRemovedType }
func (e KeyRemoved) SpecVersion() string   { return "1.0" }
func (e KeyRemoved) Source() string        { return Source }
func (e KeyRemoved) Subject() string       { return subjectFor(e.ApplicationCode, e.Key) }
func (e KeyRemoved) Time() time.Time       { return e.Metadata.OccurredAt }
func (e KeyRemoved) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e KeyRemoved) CorrelationID() string { return e.Metadata.CorrelationID }
func (e KeyRemoved) CausationID() string   { return e.Metadata.CausationID }
func (e KeyRemoved) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e KeyRemoved) MessageGroup() string  { return groupFor(e.ApplicationCode) }
func (e KeyRemoved) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		ApplicationCode string `json:"applicationCode"`
		Key             string `json:"key"`
	}{e.ApplicationCode, e.Key})
}

// KeysSyncedType is the rollup of an application's searchable-key sync.
const KeysSyncedType = "platform:admin:searchable-key:synced"

// SearchableKeysSynced is the rollup of one sync: how many listed keys were
// created, how many unlisted API keys were removed, and how many listed keys
// were already declared. It follows one KeyDeclared or KeyRemoved per key touched.
type SearchableKeysSynced struct {
	Metadata        usecase.EventMetadata
	ApplicationCode string
	Created         uint32
	Removed         uint32
	Unchanged       uint32
}

func (e SearchableKeysSynced) EventID() string       { return e.Metadata.EventID }
func (e SearchableKeysSynced) EventType() string     { return KeysSyncedType }
func (e SearchableKeysSynced) SpecVersion() string   { return "1.0" }
func (e SearchableKeysSynced) Source() string        { return Source }
func (e SearchableKeysSynced) Subject() string       { return "platform.searchablekeys." + e.ApplicationCode }
func (e SearchableKeysSynced) Time() time.Time       { return e.Metadata.OccurredAt }
func (e SearchableKeysSynced) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e SearchableKeysSynced) CorrelationID() string { return e.Metadata.CorrelationID }
func (e SearchableKeysSynced) CausationID() string   { return e.Metadata.CausationID }
func (e SearchableKeysSynced) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e SearchableKeysSynced) MessageGroup() string  { return groupFor(e.ApplicationCode) }
func (e SearchableKeysSynced) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		ApplicationCode string `json:"applicationCode"`
		Created         uint32 `json:"created"`
		Removed         uint32 `json:"removed"`
		Unchanged       uint32 `json:"unchanged"`
	}{e.ApplicationCode, e.Created, e.Removed, e.Unchanged})
}
