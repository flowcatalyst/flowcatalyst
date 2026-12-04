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

// The offboarding's events (docs/client-lifecycle-spec.md section 5.3): ids and
// dates only. Each is a [Concern]: the platform's sink raises the revisions of
// the pairs concerned and announces to each application, in the transaction of
// the change (section 4.2).
const (
	OffboardingAnnouncedType = "platform:admin:client:offboarding-announced"
	OffboardingCancelledType = "platform:admin:client:offboarding-cancelled"
	OffboardingClaimedType   = "platform:admin:client:offboarding-claimed"
	OffboardingReportedType  = "platform:admin:client:offboarding-reported"
	// OffboardingSource is the source of the four, the client's own
	// (platform:admin), like the client's other events.
	OffboardingSource = "platform:admin"
)

func offboardingSubject(clientID string) string { return "platform.client." + clientID }

// The client's message group, so an offboarding's events keep their order with
// the client's other events.
func offboardingGroup(clientID string) string { return "platform:client:" + clientID }

// AnnouncedOffboarding is one application's offboarding in an announcement.
type AnnouncedOffboarding struct {
	OffboardingID string    `json:"offboardingId"`
	ApplicationID string    `json:"applicationId"`
	OffboardDate  time.Time `json:"offboardDate"`
}

// OffboardingAnnounced: an operator announced one offboarding per application
// named, in one transaction.
type OffboardingAnnounced struct {
	Metadata     usecase.EventMetadata
	ClientID     string
	Offboardings []AnnouncedOffboarding
}

func (e OffboardingAnnounced) EventID() string       { return e.Metadata.EventID }
func (e OffboardingAnnounced) EventType() string     { return OffboardingAnnouncedType }
func (e OffboardingAnnounced) SpecVersion() string   { return "1.0" }
func (e OffboardingAnnounced) Source() string        { return OffboardingSource }
func (e OffboardingAnnounced) Subject() string       { return offboardingSubject(e.ClientID) }
func (e OffboardingAnnounced) Time() time.Time       { return e.Metadata.OccurredAt }
func (e OffboardingAnnounced) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e OffboardingAnnounced) CorrelationID() string { return e.Metadata.CorrelationID }
func (e OffboardingAnnounced) CausationID() string   { return e.Metadata.CausationID }
func (e OffboardingAnnounced) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e OffboardingAnnounced) MessageGroup() string  { return offboardingGroup(e.ClientID) }
func (e OffboardingAnnounced) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		ClientID     string                 `json:"clientId"`
		Offboardings []AnnouncedOffboarding `json:"offboardings"`
	}{e.ClientID, e.Offboardings})
}

// LifecycleConcern: every application named.
func (e OffboardingAnnounced) LifecycleConcern() Concerned {
	apps := make([]string, 0, len(e.Offboardings))
	for _, o := range e.Offboardings {
		apps = append(apps, o.ApplicationID)
	}
	return Concerned{ClientID: e.ClientID, ApplicationIDs: apps}
}

// offboardingChange is the shape of the other three: one offboarding of one
// application.
type offboardingChange struct {
	Metadata      usecase.EventMetadata
	ClientID      string
	OffboardingID string
	ApplicationID string
}

func (e offboardingChange) EventID() string       { return e.Metadata.EventID }
func (e offboardingChange) SpecVersion() string   { return "1.0" }
func (e offboardingChange) Source() string        { return OffboardingSource }
func (e offboardingChange) Subject() string       { return offboardingSubject(e.ClientID) }
func (e offboardingChange) Time() time.Time       { return e.Metadata.OccurredAt }
func (e offboardingChange) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e offboardingChange) CorrelationID() string { return e.Metadata.CorrelationID }
func (e offboardingChange) CausationID() string   { return e.Metadata.CausationID }
func (e offboardingChange) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e offboardingChange) MessageGroup() string  { return offboardingGroup(e.ClientID) }
func (e offboardingChange) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		ClientID      string `json:"clientId"`
		OffboardingID string `json:"offboardingId"`
		ApplicationID string `json:"applicationId"`
	}{e.ClientID, e.OffboardingID, e.ApplicationID})
}

// LifecycleConcern: the offboarding's application.
func (e offboardingChange) LifecycleConcern() Concerned {
	return Concerned{ClientID: e.ClientID, ApplicationIDs: []string{e.ApplicationID}}
}

func changeOf(ec usecase.ExecutionContext, eventType string, o *Offboarding) offboardingChange {
	return offboardingChange{
		Metadata:      usecase.NewEventMetadata(ec, eventType, OffboardingSource, offboardingSubject(o.ClientID)),
		ClientID:      o.ClientID,
		OffboardingID: o.ID,
		ApplicationID: o.ApplicationID,
	}
}

// OffboardingCancelled: the operator cancelled an offboarding before a claim.
type OffboardingCancelled struct{ offboardingChange }

func (e OffboardingCancelled) EventType() string { return OffboardingCancelledType }

// NewOffboardingCancelled is the event of o's cancel.
func NewOffboardingCancelled(ec usecase.ExecutionContext, o *Offboarding) OffboardingCancelled {
	return OffboardingCancelled{changeOf(ec, OffboardingCancelledType, o)}
}

// OffboardingClaimed: the application answered "yes, purge".
type OffboardingClaimed struct{ offboardingChange }

func (e OffboardingClaimed) EventType() string { return OffboardingClaimedType }

// NewOffboardingClaimed is the event of o's claim.
func NewOffboardingClaimed(ec usecase.ExecutionContext, o *Offboarding) OffboardingClaimed {
	return OffboardingClaimed{changeOf(ec, OffboardingClaimedType, o)}
}

// OffboardingReported: the application reported its purge; the platform
// removed what it holds for the pair in the same transaction.
type OffboardingReported struct{ offboardingChange }

func (e OffboardingReported) EventType() string { return OffboardingReportedType }

// NewOffboardingReported is the event of o's report.
func NewOffboardingReported(ec usecase.ExecutionContext, o *Offboarding) OffboardingReported {
	return OffboardingReported{changeOf(ec, OffboardingReportedType, o)}
}

// Each is announced; a change of signature must not drop one silently.
var (
	_ Concern             = OffboardingAnnounced{}
	_ Concern             = OffboardingCancelled{}
	_ Concern             = OffboardingClaimed{}
	_ Concern             = OffboardingReported{}
	_ usecase.DomainEvent = OffboardingAnnounced{}
	_ usecase.DomainEvent = OffboardingCancelled{}
	_ usecase.DomainEvent = OffboardingClaimed{}
	_ usecase.DomainEvent = OffboardingReported{}
)
