// Package operations holds the protected-resource use cases (docs/mcp-auth-spec.md section 2).
package operations

import (
	"encoding/json"
	"time"

	"github.com/flowcatalyst/go-sdk/usecase"
)

// Event types and source.
const (
	ResourcesSyncedType = "platform:admin:oauth-resource:synced"
	ResourceSourceConst = "platform:admin"
)

// ResourcesSynced is the rollup event of a resources sync: what the sync created, renamed and
// deleted, and the URIs the application now declares.
type ResourcesSynced struct {
	Metadata        usecase.EventMetadata
	ApplicationCode string
	Created         uint32
	Updated         uint32
	Deleted         uint32
	SyncedURIs      []string
}

func (e ResourcesSynced) EventID() string       { return e.Metadata.EventID }
func (e ResourcesSynced) EventType() string     { return ResourcesSyncedType }
func (e ResourcesSynced) SpecVersion() string   { return "1.0" }
func (e ResourcesSynced) Source() string        { return ResourceSourceConst }
func (e ResourcesSynced) Subject() string       { return "platform.oauth-resources." + e.ApplicationCode }
func (e ResourcesSynced) Time() time.Time       { return e.Metadata.OccurredAt }
func (e ResourcesSynced) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e ResourcesSynced) CorrelationID() string { return e.Metadata.CorrelationID }
func (e ResourcesSynced) CausationID() string   { return e.Metadata.CausationID }
func (e ResourcesSynced) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e ResourcesSynced) MessageGroup() string {
	return "platform:oauth-resources:" + e.ApplicationCode
}

func (e ResourcesSynced) ToDataJSON() ([]byte, error) {
	uris := e.SyncedURIs
	if uris == nil {
		uris = []string{}
	}
	return json.Marshal(struct {
		ApplicationCode string   `json:"applicationCode"`
		Created         uint32   `json:"created"`
		Updated         uint32   `json:"updated"`
		Deleted         uint32   `json:"deleted"`
		SyncedURIs      []string `json:"syncedUris"`
	}{e.ApplicationCode, e.Created, e.Updated, e.Deleted, uris})
}
