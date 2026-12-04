// Package operations holds the mail type use cases (docs/mail-spec.md section 2): the sync, and the
// operator's settings of a type.
package operations

import (
	"encoding/json"
	"time"

	"github.com/flowcatalyst/go-sdk/usecase"
)

// Event types and source.
const (
	MailTypesSyncedType = "platform:mail:types:synced"
	MailTypeUpdatedType = "platform:mail:type:updated"
	MailSourceConst     = "platform:mail"
)

// MailTypesSynced is the rollup event of a mail-type sync: what it created and changed.
type MailTypesSynced struct {
	Metadata        usecase.EventMetadata
	ApplicationCode string
	Created         uint32
	Updated         uint32
	SyncedCodes     []string
}

func (e MailTypesSynced) EventID() string       { return e.Metadata.EventID }
func (e MailTypesSynced) EventType() string     { return MailTypesSyncedType }
func (e MailTypesSynced) SpecVersion() string   { return "1.0" }
func (e MailTypesSynced) Source() string        { return MailSourceConst }
func (e MailTypesSynced) Subject() string       { return "platform.mail-types." + e.ApplicationCode }
func (e MailTypesSynced) Time() time.Time       { return e.Metadata.OccurredAt }
func (e MailTypesSynced) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e MailTypesSynced) CorrelationID() string { return e.Metadata.CorrelationID }
func (e MailTypesSynced) CausationID() string   { return e.Metadata.CausationID }
func (e MailTypesSynced) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e MailTypesSynced) MessageGroup() string  { return "platform:mail-types:" + e.ApplicationCode }

func (e MailTypesSynced) ToDataJSON() ([]byte, error) {
	codes := e.SyncedCodes
	if codes == nil {
		codes = []string{}
	}
	return json.Marshal(struct {
		ApplicationCode string   `json:"applicationCode"`
		Created         uint32   `json:"created"`
		Updated         uint32   `json:"updated"`
		SyncedCodes     []string `json:"syncedCodes"`
	}{e.ApplicationCode, e.Created, e.Updated, codes})
}

// MailTypeUpdated is an operator's change of a type's settings: essential, and the repeat window
// in force (null: the declared one).
type MailTypeUpdated struct {
	Metadata            usecase.EventMetadata
	TypeID              string
	Code                string
	Essential           bool
	RepeatWindowSeconds *int32
}

func (e MailTypeUpdated) EventID() string       { return e.Metadata.EventID }
func (e MailTypeUpdated) EventType() string     { return MailTypeUpdatedType }
func (e MailTypeUpdated) SpecVersion() string   { return "1.0" }
func (e MailTypeUpdated) Source() string        { return MailSourceConst }
func (e MailTypeUpdated) Subject() string       { return "platform.mail-type." + e.TypeID }
func (e MailTypeUpdated) Time() time.Time       { return e.Metadata.OccurredAt }
func (e MailTypeUpdated) PrincipalID() string   { return e.Metadata.PrincipalID }
func (e MailTypeUpdated) CorrelationID() string { return e.Metadata.CorrelationID }
func (e MailTypeUpdated) CausationID() string   { return e.Metadata.CausationID }
func (e MailTypeUpdated) ExecutionID() string   { return e.Metadata.ExecutionID }
func (e MailTypeUpdated) MessageGroup() string  { return "platform:mail-type:" + e.TypeID }

func (e MailTypeUpdated) ToDataJSON() ([]byte, error) {
	return json.Marshal(struct {
		TypeID              string `json:"typeId"`
		Code                string `json:"code"`
		Essential           bool   `json:"essential"`
		RepeatWindowSeconds *int32 `json:"repeatWindowSeconds"`
	}{e.TypeID, e.Code, e.Essential, e.RepeatWindowSeconds})
}
