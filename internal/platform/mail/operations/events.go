// Package operations holds the operator's mail use cases (docs/mail-spec.md sections 5 and 7):
// limits, pauses, the suppression list, domains, senders and an application's settings. Every one
// is an operator's act (auth.CanManageMail), audited.
package operations

import (
	"encoding/json"
	"time"

	"github.com/flowcatalyst/go-sdk/usecase"
)

// The operator's event types. None is addressed: no application receives them.
const (
	LimitSetType           = "platform:mail:limit:set"
	LimitRemovedType       = "platform:mail:limit:removed"
	ApplicationPausedType  = "platform:mail:application:paused"
	ApplicationResumedType = "platform:mail:application:resumed"
	SuppressionRemovedType = "platform:mail:suppression:removed"
	DomainCreatedType      = "platform:mail:domain:created"
	DomainVerifiedType     = "platform:mail:domain:verified"
	DomainCheckedType      = "platform:mail:domain:checked"
	DomainRemovedType      = "platform:mail:domain:removed"
	SenderSetType          = "platform:mail:sender:set"
	SenderRemovedType      = "platform:mail:sender:removed"
	SettingsUpdatedType    = "platform:mail:settings:updated"
	sourceConst            = "platform:mail"
)

// meta is the metadata shared by the operator's events.
type meta struct{ Metadata usecase.EventMetadata }

func (e meta) EventID() string       { return e.Metadata.EventID }
func (e meta) EventType() string     { return e.Metadata.Type }
func (e meta) SpecVersion() string   { return "1.0" }
func (e meta) Source() string        { return sourceConst }
func (e meta) Subject() string       { return e.Metadata.Subject }
func (e meta) Time() time.Time       { return e.Metadata.OccurredAt }
func (e meta) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e meta) CorrelationID() string { return e.Metadata.CorrelationID }
func (e meta) CausationID() string   { return e.Metadata.CausationID }
func (e meta) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e meta) MessageGroup() string  { return e.Metadata.MessageGroup }

// newMeta builds the metadata of an operator's event about the subject.
func newMeta(ec usecase.ExecutionContext, eventType, subject string) meta {
	return meta{usecase.NewEventMetadata(ec, eventType, sourceConst, subject)}
}

// LimitSet is a limit set (created or replaced).
type LimitSet struct {
	meta
	LimitID         string
	Level           string
	ClientID        *string
	ApplicationCode *string
	Subdomain       *string
	TypeCode        *string
	PerHour         *int64
	PerDay          *int64
	PerMonth        *int64
	Action          string
}

func (e LimitSet) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		LimitID         string  `json:"limitId"`
		Level           string  `json:"level"`
		ClientID        *string `json:"clientId,omitempty"`
		ApplicationCode *string `json:"applicationCode,omitempty"`
		Subdomain       *string `json:"subdomain,omitempty"`
		TypeCode        *string `json:"typeCode,omitempty"`
		PerHour         *int64  `json:"perHour"`
		PerDay          *int64  `json:"perDay"`
		PerMonth        *int64  `json:"perMonth"`
		Action          string  `json:"action"`
	}{e.LimitID, e.Level, e.ClientID, e.ApplicationCode, e.Subdomain, e.TypeCode, e.PerHour, e.PerDay, e.PerMonth, e.Action})
}

// LimitRemoved is a limit removed.
type LimitRemoved struct {
	meta
	LimitID string
	Level   string
}

func (e LimitRemoved) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		LimitID string `json:"limitId"`
		Level   string `json:"level"`
	}{e.LimitID, e.Level})
}

// ApplicationPause is an application (or an application and a client) paused or resumed by an
// operator: ApplicationPausedType or ApplicationResumedType.
type ApplicationPause struct {
	meta
	PauseID         string
	ApplicationCode string
	ClientID        *string
}

func (e ApplicationPause) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		PauseID         string  `json:"pauseId"`
		ApplicationCode string  `json:"applicationCode"`
		ClientID        *string `json:"clientId,omitempty"`
	}{e.PauseID, e.ApplicationCode, e.ClientID})
}

// SuppressionRemoved is an entry of the suppression list removed by an operator. The address is
// not in the event (it stays in the record only while it is suppressed).
type SuppressionRemoved struct {
	meta
	SuppressionID string
	ClientID      *string
	Reason        string
}

func (e SuppressionRemoved) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		SuppressionID string  `json:"suppressionId"`
		ClientID      *string `json:"clientId,omitempty"`
		Reason        string  `json:"reason"`
	}{e.SuppressionID, e.ClientID, e.Reason})
}

// DomainEvent is a domain created, checked, verified or removed: DomainCreatedType,
// DomainCheckedType, DomainVerifiedType or DomainRemovedType. Status is a check's outcome.
type DomainEvent struct {
	meta
	DomainID string
	Domain   string
	ClientID *string
	Status   string
}

func (e DomainEvent) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		DomainID string  `json:"domainId"`
		Domain   string  `json:"domain"`
		ClientID *string `json:"clientId,omitempty"`
		Status   string  `json:"status,omitempty"`
	}{e.DomainID, e.Domain, e.ClientID, e.Status})
}

// SenderSet is a sender set (created or replaced).
type SenderSet struct {
	meta
	SenderID        string
	ApplicationCode string
	ClientID        *string
	Code            string
	Address         string
}

func (e SenderSet) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		SenderID        string  `json:"senderId"`
		ApplicationCode string  `json:"applicationCode"`
		ClientID        *string `json:"clientId,omitempty"`
		Code            string  `json:"code"`
		Address         string  `json:"address"`
	}{e.SenderID, e.ApplicationCode, e.ClientID, e.Code, e.Address})
}

// SenderRemoved is a sender removed.
type SenderRemoved struct {
	meta
	SenderID        string
	ApplicationCode string
	ClientID        *string
	Code            string
}

func (e SenderRemoved) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		SenderID        string  `json:"senderId"`
		ApplicationCode string  `json:"applicationCode"`
		ClientID        *string `json:"clientId,omitempty"`
		Code            string  `json:"code"`
	}{e.SenderID, e.ApplicationCode, e.ClientID, e.Code})
}

// SettingsUpdated is an application's mail settings changed.
type SettingsUpdated struct {
	meta
	ApplicationCode  string
	IngestPaused     bool
	IngestRate       *int32
	IngestBurst      *int32
	RecipientPerHour *int32
	RecipientPerDay  *int32
}

func (e SettingsUpdated) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		ApplicationCode  string `json:"applicationCode"`
		IngestPaused     bool   `json:"ingestPaused"`
		IngestRate       *int32 `json:"ingestRate"`
		IngestBurst      *int32 `json:"ingestBurst"`
		RecipientPerHour *int32 `json:"recipientPerHour"`
		RecipientPerDay  *int32 `json:"recipientPerDay"`
	}{e.ApplicationCode, e.IngestPaused, e.IngestRate, e.IngestBurst, e.RecipientPerHour, e.RecipientPerDay})
}
