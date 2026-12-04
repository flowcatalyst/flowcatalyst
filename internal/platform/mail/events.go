package mail

import (
	"encoding/json"
	"time"

	"github.com/flowcatalyst/go-sdk/usecase"
)

// The event types an application receives about its own mail (docs/mail-spec.md section 9; the
// framework's flowcatalyst.MailOutcomeEvents). Each is written addressed to the sending
// application and for the mail's client.
const (
	DeliverySentType       = "platform:mail:delivery:sent"
	DeliveryDeliveredType  = "platform:mail:delivery:delivered"
	DeliveryBouncedType    = "platform:mail:delivery:bounced"
	DeliveryComplainedType = "platform:mail:delivery:complained"
	DeliveryDroppedType    = "platform:mail:delivery:dropped"
	TypePausedType         = "platform:mail:type:paused"
	TypeResumedType        = "platform:mail:type:resumed"
	SourceConst            = "platform:mail"
)

// DeliveryEvent is one outcome of one delivery. Its data carries the framework's member names
// (its contract section 15): messageId, type, reference, clientCode, recipient, and permanent for
// a bounce or reason for a drop. It is addressed to ApplicationCode and written for ClientID.
type DeliveryEvent struct {
	Metadata        usecase.EventMetadata
	DeliveryID      string
	MessageID       string
	TypeCode        string
	Reference       string
	ApplicationCode string
	// ClientID is the mail's client (clt_...), "" for a mail with no client; ClientCode its
	// identifier.
	ClientID   string
	ClientCode string
	// Recipient is the address in clear (the framework contract's ruling 9).
	Recipient string
	// Permanent is a bounce's; Reason a drop's.
	Permanent bool
	Reason    string
}

func (e DeliveryEvent) EventID() string       { return e.Metadata.EventID }
func (e DeliveryEvent) EventType() string     { return e.Metadata.Type }
func (e DeliveryEvent) SpecVersion() string   { return "1.0" }
func (e DeliveryEvent) Source() string        { return SourceConst }
func (e DeliveryEvent) Subject() string       { return "platform.mail.delivery." + e.DeliveryID }
func (e DeliveryEvent) Time() time.Time       { return e.Metadata.OccurredAt }
func (e DeliveryEvent) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e DeliveryEvent) CorrelationID() string { return e.Metadata.CorrelationID }
func (e DeliveryEvent) CausationID() string   { return e.Metadata.CausationID }
func (e DeliveryEvent) ExecutionID() string   { return e.Metadata.ExecutionID }

// MessageGroup keeps one message's outcomes in order for each subscription.
func (e DeliveryEvent) MessageGroup() string { return "platform:mail:message:" + e.MessageID }

// AudienceApplicationCode addresses the event to the sending application (decision D9).
func (e DeliveryEvent) AudienceApplicationCode() string { return e.ApplicationCode }

// EventClientID writes the event for the mail's client, so its dispatch job carries the client.
func (e DeliveryEvent) EventClientID() string { return e.ClientID }

func (e DeliveryEvent) ToDataJSON() ([]byte, error) {
	type base struct {
		MessageID  string `json:"messageId"`
		Type       string `json:"type"`
		Reference  string `json:"reference,omitempty"`
		ClientCode string `json:"clientCode,omitempty"`
		Recipient  string `json:"recipient"`
	}
	b := base{e.MessageID, e.TypeCode, e.Reference, e.ClientCode, e.Recipient}
	switch e.Metadata.Type {
	case DeliveryBouncedType:
		return json.Marshal(struct {
			base
			Permanent bool `json:"permanent"`
		}{b, e.Permanent})
	case DeliveryDroppedType:
		return json.Marshal(struct {
			base
			Reason string `json:"reason"`
		}{b, e.Reason})
	}
	return json.Marshal(b)
}

// TypePauseEvent is a type paused or resumed (TypePausedType or TypeResumedType), for every client
// (ClientID "") or for one: by an operator, or for a surge. Addressed to the type's application.
type TypePauseEvent struct {
	Metadata        usecase.EventMetadata
	PauseID         string
	TypeCode        string
	ApplicationCode string
	ClientID        string
	ClientCode      string
}

func (e TypePauseEvent) EventID() string       { return e.Metadata.EventID }
func (e TypePauseEvent) EventType() string     { return e.Metadata.Type }
func (e TypePauseEvent) SpecVersion() string   { return "1.0" }
func (e TypePauseEvent) Source() string        { return SourceConst }
func (e TypePauseEvent) Subject() string       { return "platform.mail.pause." + e.PauseID }
func (e TypePauseEvent) Time() time.Time       { return e.Metadata.OccurredAt }
func (e TypePauseEvent) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e TypePauseEvent) CorrelationID() string { return e.Metadata.CorrelationID }
func (e TypePauseEvent) CausationID() string   { return e.Metadata.CausationID }
func (e TypePauseEvent) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e TypePauseEvent) MessageGroup() string  { return "platform:mail:type:" + e.TypeCode }

// AudienceApplicationCode addresses the event to the type's application.
func (e TypePauseEvent) AudienceApplicationCode() string { return e.ApplicationCode }

// EventClientID writes the event for the paused client ("" for every client).
func (e TypePauseEvent) EventClientID() string { return e.ClientID }

func (e TypePauseEvent) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		Type       string `json:"type"`
		ClientCode string `json:"clientCode,omitempty"`
	}{e.TypeCode, e.ClientCode})
}
