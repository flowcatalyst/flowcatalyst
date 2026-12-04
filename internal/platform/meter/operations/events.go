// Package operations holds the meter use cases (docs/metering-spec.md section 2).
package operations

import (
	"encoding/json"
	"time"

	"github.com/flowcatalyst/go-sdk/usecase"
)

// Event types and source.
const (
	MetersSyncedType = "platform:usage:meters:synced"
	MeterSourceConst = "platform:usage"
)

// MetersSynced is the rollup event of a meters sync: what the sync created, changed and retired.
type MetersSynced struct {
	Metadata        usecase.EventMetadata
	ApplicationCode string
	Created         uint32
	Updated         uint32
	Retired         uint32
	SyncedCodes     []string
}

func (e MetersSynced) EventID() string       { return e.Metadata.EventID }
func (e MetersSynced) EventType() string     { return MetersSyncedType }
func (e MetersSynced) SpecVersion() string   { return "1.0" }
func (e MetersSynced) Source() string        { return MeterSourceConst }
func (e MetersSynced) Subject() string       { return "platform.meters." + e.ApplicationCode }
func (e MetersSynced) Time() time.Time       { return e.Metadata.OccurredAt }
func (e MetersSynced) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e MetersSynced) CorrelationID() string { return e.Metadata.CorrelationID }
func (e MetersSynced) CausationID() string   { return e.Metadata.CausationID }
func (e MetersSynced) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e MetersSynced) MessageGroup() string  { return "platform:meters:" + e.ApplicationCode }

func (e MetersSynced) ToDataJSON() ([]byte, error) {
	codes := e.SyncedCodes
	if codes == nil {
		codes = []string{}
	}
	return json.Marshal(struct {
		ApplicationCode string   `json:"applicationCode"`
		Created         uint32   `json:"created"`
		Updated         uint32   `json:"updated"`
		Retired         uint32   `json:"retired"`
		SyncedCodes     []string `json:"syncedCodes"`
	}{e.ApplicationCode, e.Created, e.Updated, e.Retired, codes})
}
