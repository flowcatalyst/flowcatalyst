package outbox

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// TypeUsage is the row type of a usage record (docs/metering-spec.md section 3; framework
// metering contract section 4): the platform's outbox processor sends the payload, with the other
// USAGE rows', to POST /api/usage/batch, which adds it to the platform's ledger and counters once.
// The platform (and any other drainer) must know the type before an application writes one: an
// older drainer posts an unknown type to the bare platform URL and fails the row.
const TypeUsage = "USAGE"

// The bounds of a usage record (framework metering contract section 3).
const (
	// MinUsageQuantity and MaxUsageQuantity bound a record's quantity: a whole number of the
	// meter's unit, so that one bug cannot write a statement no one can correct.
	MinUsageQuantity int64 = 1
	MaxUsageQuantity int64 = 1_000_000_000_000
	// MaxUsageReferenceLength is the longest reference, in characters.
	MaxUsageReferenceLength = 200
	// MaxUsageMeterLength is the longest meter code, in characters.
	MaxUsageMeterLength = 255
	// MaxUsageIDLength is the longest entry id the platform takes.
	MaxUsageIDLength = 64
	// MaxUsageCorrelationIDLength is the longest correlation id the platform takes.
	MaxUsageCorrelationIDLength = 100
)

// The codes of a usage record the writer refuses. The platform answers the same faults with
// INVALID_ITEM (and METER_NOT_FOUND, METER_NOT_OWNED, CLIENT_NOT_FOUND, CLIENT_FORBIDDEN for what
// only it can know).
const (
	UsageMeterInvalid       = "METER_INVALID"
	UsageQuantityInvalid    = "QUANTITY_INVALID"
	UsageOccurredAtInvalid  = "OCCURRED_AT_INVALID"
	UsageClientInvalid      = "CLIENT_INVALID"
	UsageCorrelationInvalid = "CORRELATION_INVALID"
	UsageReferenceInvalid   = "REFERENCE_INVALID"
	UsageIDInvalid          = "USAGE_ID_INVALID"
)

// UsageError is a usage record the writer refuses; Code is one of the Usage* codes above.
type UsageError struct{ Code, Message string }

func (e *UsageError) Error() string { return "invalid usage: " + e.Code + ": " + e.Message }

func refuseUsage(code, format string, args ...any) error {
	return &UsageError{Code: code, Message: fmt.Sprintf(format, args...)}
}

var (
	// usageMeterPattern is the four-segment code of an event type:
	// {application}:{subdomain}:{aggregate}:{meter}.
	usageMeterPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*:[a-z][a-z0-9-]*:[a-z][a-z0-9-]*:[a-z][a-z0-9-]*$`)
	usageIDPattern    = regexp.MustCompile(`^[0-9A-Za-z_-]{1,64}$`)
)

// Usage is a quantity recorded on a meter, written to the outbox in the same transaction as the
// change that caused it, so it is counted exactly when the change commits and exactly once (the
// row id is the entry's id: a row delivered twice adds nothing). Build it with NewUsage and the
// With* methods, then UsageRow. Recording never fails because of a quota: a quota is checked
// before the work, never applied to the record of it.
type Usage struct {
	// ID is the row id and the entry's id; a 13-character TSID is generated when empty. At most 64
	// characters [0-9A-Za-z_-].
	ID string
	// Meter is the meter's code, {application}:{subdomain}:{aggregate}:{meter}, a meter the
	// application declared and synced.
	Meter string
	// Quantity is a whole number from 1 to 1,000,000,000,000 of the meter's unit.
	Quantity int64
	// OccurredAt is the instant the usage happened (the use case's clock); it decides the hour,
	// day and month it is counted in.
	OccurredAt time.Time
	// ClientCode is the client the usage is for (its identifier). Empty: the writer's
	// Config.ClientCode. A usage record always names a client: PlatformClientCode is refused.
	ClientCode string
	// CorrelationID is the correlation id of the change; required.
	CorrelationID string
	// Reference is the id of the thing the usage is for (an order, a file), at most 200
	// characters. Never a person's name, address or e-mail: the ledger is kept as written.
	Reference string
	// MessageGroup is the outbox message group; empty writes the row ungrouped (the order of a
	// sum does not matter, and ungrouped rows are delivered in concurrent batches).
	MessageGroup string
}

// NewUsage starts a usage record of quantity on meter at occurredAt.
func NewUsage(meter string, quantity int64, occurredAt time.Time) Usage {
	return Usage{Meter: meter, Quantity: quantity, OccurredAt: occurredAt}
}

func (u Usage) WithID(id string) Usage              { u.ID = id; return u }
func (u Usage) WithClientCode(code string) Usage    { u.ClientCode = code; return u }
func (u Usage) WithCorrelationID(id string) Usage   { u.CorrelationID = id; return u }
func (u Usage) WithReference(ref string) Usage      { u.Reference = ref; return u }
func (u Usage) WithMessageGroup(group string) Usage { u.MessageGroup = group; return u }

// Validate applies the contract's rules to the record as built (the client is resolved by
// UsagePayload, which validates it too). The error is a *UsageError.
func (u Usage) Validate() error {
	if len(u.Meter) > MaxUsageMeterLength || !usageMeterPattern.MatchString(u.Meter) {
		return refuseUsage(UsageMeterInvalid, "a meter is {application}:{subdomain}:{aggregate}:{meter}, each [a-z][a-z0-9-]*, at most %d characters: %q", MaxUsageMeterLength, u.Meter)
	}
	if u.Quantity < MinUsageQuantity || u.Quantity > MaxUsageQuantity {
		return refuseUsage(UsageQuantityInvalid, "a quantity is a whole number from %d to %d: %d", MinUsageQuantity, MaxUsageQuantity, u.Quantity)
	}
	if u.OccurredAt.IsZero() {
		return refuseUsage(UsageOccurredAtInvalid, "occurredAt is required")
	}
	if id := strings.TrimSpace(u.CorrelationID); id == "" || len(u.CorrelationID) > MaxUsageCorrelationIDLength {
		return refuseUsage(UsageCorrelationInvalid, "correlationId is 1 to %d characters", MaxUsageCorrelationIDLength)
	}
	if len([]rune(u.Reference)) > MaxUsageReferenceLength {
		return refuseUsage(UsageReferenceInvalid, "a reference is at most %d characters", MaxUsageReferenceLength)
	}
	if u.ID != "" && !usageIDPattern.MatchString(u.ID) {
		return refuseUsage(UsageIDInvalid, "id must match [0-9A-Za-z_-]{1,%d}", MaxUsageIDLength)
	}
	if len(u.ClientCode) > 100 || (u.ClientCode != "" && strings.TrimSpace(u.ClientCode) == "") {
		return refuseUsage(UsageClientInvalid, "clientCode must be 1 to 100 characters")
	}
	if len(u.MessageGroup) > 255 {
		return refuseUsage(UsageMeterInvalid, "messageGroup is at most 255 characters")
	}
	return nil
}

// usagePayload is the USAGE row's payload and POST /api/usage/batch's item, members in the
// contract's order: id, meter, quantity, occurredAt, clientCode, correlationId, reference.
type usagePayload struct {
	ID            string `json:"id"`
	Meter         string `json:"meter"`
	Quantity      int64  `json:"quantity"`
	OccurredAt    string `json:"occurredAt"`
	ClientCode    string `json:"clientCode"`
	CorrelationID string `json:"correlationId"`
	Reference     string `json:"reference,omitempty"`
}

// UsagePayload validates the record, applies its defaults (a generated id, the writer's client)
// and serialises it as POST /api/usage/batch's item. It returns the resolved record.
func UsagePayload(u Usage, cfg Config) (Usage, []byte, error) {
	if err := u.Validate(); err != nil {
		return u, nil, err
	}
	code := strings.TrimSpace(u.ClientCode)
	if code == "" {
		code = strings.TrimSpace(cfg.ClientCode)
	}
	if code == "" || code == PlatformClientCode {
		return u, nil, refuseUsage(UsageClientInvalid, "a usage record names a client: set the record's clientCode or the writer's")
	}
	u.ClientCode = code
	if u.ID == "" {
		u.ID = newRowID()
	}
	b, err := marshal(usagePayload{
		ID: u.ID, Meter: u.Meter, Quantity: u.Quantity, OccurredAt: FormatInstant(u.OccurredAt),
		ClientCode: code, CorrelationID: u.CorrelationID, Reference: u.Reference,
	})
	if err != nil {
		return u, nil, err
	}
	return u, b, nil
}

// UsageRow builds the USAGE row of a record: the row id is the entry's id, no message group unless
// the record names one.
func UsageRow(cfg Config, u Usage) (Row, error) {
	resolved, payload, err := UsagePayload(u, cfg)
	if err != nil {
		return Row{}, err
	}
	return Row{
		ID: resolved.ID, Type: TypeUsage, MessageGroup: resolved.MessageGroup, Payload: payload,
		ClientID: cfg.ClientID, CreatedAt: cfg.now(),
	}, nil
}
