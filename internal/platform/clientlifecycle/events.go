package clientlifecycle

import (
	"encoding/json"
	"time"

	"github.com/flowcatalyst/go-sdk/usecase"
)

const (
	// ClientChangedType is the announcement (docs/client-lifecycle-spec.md
	// section 4.1): what the platform says about a client to one application
	// changed. It is addressed to that application.
	ClientChangedType = "platform:lifecycle:client:changed"
	// Source is the announcement's source.
	Source = "platform:lifecycle"
)

// ClientChanged is the announcement. Its data names the client's id and
// nothing else; the application reads the answer (section 3) and applies it
// by revision. It is written addressed to Audience: the fan-out delivers it
// only to that application's own subscriptions.
type ClientChanged struct {
	Metadata usecase.EventMetadata
	ClientID string
	// Audience is the code of the one application it is delivered to.
	Audience string
}

func (e ClientChanged) EventID() string       { return e.Metadata.EventID }
func (e ClientChanged) EventType() string     { return ClientChangedType }
func (e ClientChanged) SpecVersion() string   { return "1.0" }
func (e ClientChanged) Source() string        { return Source }
func (e ClientChanged) Subject() string       { return "platform.client." + e.ClientID }
func (e ClientChanged) Time() time.Time       { return e.Metadata.OccurredAt }
func (e ClientChanged) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e ClientChanged) CorrelationID() string { return e.Metadata.CorrelationID }
func (e ClientChanged) CausationID() string   { return e.Metadata.CausationID }
func (e ClientChanged) ExecutionID() string   { return e.Metadata.ExecutionID }

// MessageGroup is the same for every announcement about one client, whatever
// its cause, so a suspension and a disabling reach a subscription in the order
// they were committed (section 4.4).
func (e ClientChanged) MessageGroup() string { return "platform:client-lifecycle:" + e.ClientID }

// AudienceApplicationCode is the application the event is addressed to
// (platformsink writes it to msg_events.audience_application_code).
func (e ClientChanged) AudienceApplicationCode() string { return e.Audience }

func (e ClientChanged) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		ClientID string `json:"clientId"`
	}{e.ClientID})
}
