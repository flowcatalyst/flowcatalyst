// Package operations holds the metering use cases an operator runs (docs/metering-spec.md
// sections 5 and 6): quotas, and (later) adjustments.
package operations

import (
	"encoding/json"
	"time"

	"github.com/flowcatalyst/go-sdk/usecase"
)

// Event types and source.
const (
	QuotaSetType     = "platform:usage:quota:set"
	QuotaRemovedType = "platform:usage:quota:removed"
	Source           = "platform:usage"
)

type quotaEvent struct {
	Metadata  usecase.EventMetadata
	QuotaID   string
	ClientID  string
	MeterCode string
}

func newQuotaEvent(ec usecase.ExecutionContext, eventType, quotaID, clientID, meterCode string) quotaEvent {
	return quotaEvent{
		Metadata: usecase.NewEventMetadata(ec, eventType, Source, "platform.usage.quota."+quotaID),
		QuotaID:  quotaID, ClientID: clientID, MeterCode: meterCode,
	}
}

func (e quotaEvent) EventID() string       { return e.Metadata.EventID }
func (e quotaEvent) EventType() string     { return e.Metadata.Type }
func (e quotaEvent) SpecVersion() string   { return "1.0" }
func (e quotaEvent) Source() string        { return Source }
func (e quotaEvent) Subject() string       { return e.Metadata.Subject }
func (e quotaEvent) Time() time.Time       { return e.Metadata.OccurredAt }
func (e quotaEvent) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e quotaEvent) CorrelationID() string { return e.Metadata.CorrelationID }
func (e quotaEvent) CausationID() string   { return e.Metadata.CausationID }
func (e quotaEvent) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e quotaEvent) MessageGroup() string  { return "platform:usage:quota:" + e.ClientID }

// QuotaSet is emitted when an operator sets (creates or replaces) a client's quota on a meter.
type QuotaSet struct {
	quotaEvent
	PerHour, PerDay, PerMonth *int64
}

func (e QuotaSet) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		QuotaID   string `json:"quotaId"`
		ClientID  string `json:"clientId"`
		MeterCode string `json:"meterCode"`
		PerHour   *int64 `json:"perHour"`
		PerDay    *int64 `json:"perDay"`
		PerMonth  *int64 `json:"perMonth"`
	}{e.QuotaID, e.ClientID, e.MeterCode, e.PerHour, e.PerDay, e.PerMonth})
}

// QuotaRemoved is emitted when an operator removes a quota.
type QuotaRemoved struct{ quotaEvent }

func (e QuotaRemoved) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		QuotaID   string `json:"quotaId"`
		ClientID  string `json:"clientId"`
		MeterCode string `json:"meterCode"`
	}{e.QuotaID, e.ClientID, e.MeterCode})
}
