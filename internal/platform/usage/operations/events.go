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
	QuotaSetType           = "platform:usage:quota:set"
	QuotaRemovedType       = "platform:usage:quota:removed"
	StatementClosedType    = "platform:usage:statement:closed"
	AdjustmentRecordedType = "platform:usage:adjustment:recorded"
	Source                 = "platform:usage"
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

// usageEvent is the envelope of the statement and adjustment events.
type usageEvent struct {
	Metadata usecase.EventMetadata
	ClientID string
}

func newUsageEvent(ec usecase.ExecutionContext, eventType, subject, clientID string) usageEvent {
	return usageEvent{Metadata: usecase.NewEventMetadata(ec, eventType, Source, subject), ClientID: clientID}
}

func (e usageEvent) EventID() string       { return e.Metadata.EventID }
func (e usageEvent) EventType() string     { return e.Metadata.Type }
func (e usageEvent) SpecVersion() string   { return "1.0" }
func (e usageEvent) Source() string        { return Source }
func (e usageEvent) Subject() string       { return e.Metadata.Subject }
func (e usageEvent) Time() time.Time       { return e.Metadata.OccurredAt }
func (e usageEvent) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e usageEvent) CorrelationID() string { return e.Metadata.CorrelationID }
func (e usageEvent) CausationID() string   { return e.Metadata.CausationID }
func (e usageEvent) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e usageEvent) MessageGroup() string  { return "platform:usage:statement:" + e.ClientID }

// StatementClosed is emitted once per client and period when the close job writes the client's
// statement: a billing system subscribes to it and reads the statement.
type StatementClosed struct {
	usageEvent
	StatementID      string
	ClientIdentifier string
	Period           string
	ClosedAt         time.Time
	Lines            int
}

func (e StatementClosed) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		StatementID      string    `json:"statementId"`
		ClientID         string    `json:"clientId"`
		ClientIdentifier string    `json:"clientIdentifier"`
		Period           string    `json:"period"`
		ClosedAt         time.Time `json:"closedAt"`
		Lines            int       `json:"lines"`
	}{e.StatementID, e.ClientID, e.ClientIdentifier, e.Period, e.ClosedAt, e.Lines})
}

// AdjustmentRecorded is emitted when an operator records an adjustment. The reason stays in the
// record (the API and console show it); the event carries ids, the quantity and the periods.
type AdjustmentRecorded struct {
	usageEvent
	AdjustmentID string
	MeterCode    string
	Quantity     int64
	Period       string
	ForPeriod    *string
}

func (e AdjustmentRecorded) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		AdjustmentID string  `json:"adjustmentId"`
		ClientID     string  `json:"clientId"`
		MeterCode    string  `json:"meterCode"`
		Quantity     int64   `json:"quantity"`
		Period       string  `json:"period"`
		ForPeriod    *string `json:"forPeriod"`
	}{e.AdjustmentID, e.ClientID, e.MeterCode, e.Quantity, e.Period, e.ForPeriod})
}
