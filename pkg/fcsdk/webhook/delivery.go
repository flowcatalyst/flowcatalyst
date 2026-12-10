package webhook

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// Delivery is the envelope the platform POSTs to a webhook target: the
// delivery's identity and routing metadata around the event payload in Data.
// T is the type Data decodes into; use [RawDelivery] to keep the payload as
// raw JSON.
//
// A subscription configured as "data only" receives the raw event payload
// with NO envelope. [ParseDelivery] is not for those bodies: unmarshal them
// into your payload type directly.
//
// Verify the signature (see [Verifier] / [Validator]) over the raw body
// first, then parse the same bytes.
type Delivery[T any] struct {
	// ID is the dispatch job id. It is identical on every retry of the same
	// delivery, so it is the idempotency key. Always present.
	ID string `json:"id"`
	// Type is the event type code, e.g. "orders:sales:order:placed". Always present.
	Type string `json:"type"`
	// AttemptNumber is 1 on the first attempt and grows with each retry. Always >= 1.
	AttemptNumber int `json:"attemptNumber"`
	// Time is when the event was created (UTC, millisecond precision on the
	// wire). The zero Time means the member was absent. A plain time.Time
	// with omitzero is used rather than *time.Time: it round-trips cleanly
	// (zero is omitted, never emitted as 0001-01-01) and spares callers a
	// nil check.
	Time time.Time `json:"time,omitzero"`
	// DataContentType is the payload's content type. Empty when absent.
	DataContentType string `json:"dataContentType,omitempty"`
	Source          string `json:"source,omitempty"`
	Subject         string `json:"subject,omitempty"`
	CorrelationID   string `json:"correlationId,omitempty"`
	MessageGroup    string `json:"messageGroup,omitempty"`
	ClientID        string `json:"clientId,omitempty"`
	// ClientCode is only ever present together with ClientID.
	ClientCode string `json:"clientCode,omitempty"`
	// ContextData is the event's context data, the {key, value} list its
	// producer attached (for a dispatch job made directly, the job's
	// metadata), in the order sent; a key may repeat. Empty when the
	// envelope has none, including from a platform that predates it
	// (added 2026-12-10). Look a key up with [Delivery.ContextValue].
	ContextData []ContextEntry `json:"contextData,omitempty"`
	// Data is the event payload. It is the zero value of T when the member
	// is absent or null. When the stored payload was not valid JSON the
	// platform sends it as a JSON string, so T must accept a string (or use
	// [RawDelivery]) if you can receive such events.
	Data T `json:"data"`
}

// ContextEntry is one key/value pair of a delivery's context data.
type ContextEntry struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// ContextValue returns the value of the first context entry named key, and
// whether there is one.
func (d Delivery[T]) ContextValue(key string) (string, bool) {
	for _, e := range d.ContextData {
		if e.Key == key {
			return e.Value, true
		}
	}
	return "", false
}

// RawDelivery is a Delivery whose payload stays undecoded JSON.
type RawDelivery = Delivery[json.RawMessage]

// DeliveryErrorCode classifies why a body is not a valid delivery envelope.
type DeliveryErrorCode string

// Codes carried by [DeliveryError].
const (
	// DeliveryInvalidJSON: the body is not valid JSON.
	DeliveryInvalidJSON DeliveryErrorCode = "invalid_json"
	// DeliveryNotObject: the body is valid JSON but not a JSON object
	// (typical of a data-only delivery).
	DeliveryNotObject DeliveryErrorCode = "not_object"
	// DeliveryMissingField: id or type is absent, null or empty.
	DeliveryMissingField DeliveryErrorCode = "missing_field"
	// DeliveryInvalidField: a member has the wrong JSON type or value
	// (attemptNumber not an integer >= 1, a non-string where a string is
	// required, an unparseable time, a contextData that is not a list of
	// objects with a string key and a string value).
	DeliveryInvalidField DeliveryErrorCode = "invalid_field"
	// DeliveryInvalidData: data does not decode into T.
	DeliveryInvalidData DeliveryErrorCode = "invalid_data"
)

// DeliveryError is returned by [ParseDelivery]. Branch with errors.As, or
// errors.Is against the Err* sentinels below (which match on Code alone).
type DeliveryError struct {
	Code  DeliveryErrorCode
	Field string // the offending member, when one applies
	Msg   string
	Err   error // underlying cause, if any
}

// Sentinels for errors.Is.
var (
	ErrDeliveryInvalidJSON  = &DeliveryError{Code: DeliveryInvalidJSON}
	ErrDeliveryNotObject    = &DeliveryError{Code: DeliveryNotObject}
	ErrDeliveryMissingField = &DeliveryError{Code: DeliveryMissingField}
	ErrDeliveryInvalidField = &DeliveryError{Code: DeliveryInvalidField}
	ErrDeliveryInvalidData  = &DeliveryError{Code: DeliveryInvalidData}
)

func (e *DeliveryError) Error() string {
	s := "webhook: invalid delivery (" + string(e.Code) + ")"
	if e.Field != "" {
		s += " field " + e.Field
	}
	if e.Msg != "" {
		s += ": " + e.Msg
	}
	return s
}

func (e *DeliveryError) Unwrap() error { return e.Err }

// Is reports a match against another *DeliveryError with the same Code.
func (e *DeliveryError) Is(target error) bool {
	var t *DeliveryError
	return errors.As(target, &t) && t.Code == e.Code
}

func isNull(raw json.RawMessage) bool {
	return len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// ParseDelivery decodes and validates a delivery envelope from the raw
// request body. Absent and null optional members are both treated as absent;
// unknown members are ignored. Data is decoded into T.
//
// Not for data-only subscriptions, whose body is the bare payload.
func ParseDelivery[T any](body []byte) (Delivery[T], error) {
	var d Delivery[T]
	var m map[string]json.RawMessage
	trimmed := bytes.TrimSpace(body)
	if !json.Valid(trimmed) {
		return d, &DeliveryError{Code: DeliveryInvalidJSON, Msg: "body is not valid JSON"}
	}
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return d, &DeliveryError{Code: DeliveryNotObject, Msg: "body is not a JSON object (is this a data-only delivery?)"}
	}
	if err := json.Unmarshal(trimmed, &m); err != nil {
		return d, &DeliveryError{Code: DeliveryInvalidJSON, Msg: "body is not valid JSON", Err: err}
	}

	str := func(field string, required bool, dst *string) error {
		raw := m[field]
		if isNull(raw) {
			if required {
				return &DeliveryError{Code: DeliveryMissingField, Field: field, Msg: "required"}
			}
			return nil
		}
		if err := json.Unmarshal(raw, dst); err != nil {
			return &DeliveryError{Code: DeliveryInvalidField, Field: field, Msg: "must be a string", Err: err}
		}
		if required && *dst == "" {
			return &DeliveryError{Code: DeliveryMissingField, Field: field, Msg: "must not be empty"}
		}
		return nil
	}

	if err := str("id", true, &d.ID); err != nil {
		return d, err
	}
	if err := str("type", true, &d.Type); err != nil {
		return d, err
	}

	raw := m["attemptNumber"]
	if isNull(raw) {
		return d, &DeliveryError{Code: DeliveryMissingField, Field: "attemptNumber", Msg: "required"}
	}
	n, err := strconv.ParseInt(string(bytes.TrimSpace(raw)), 10, 32)
	if err != nil || n < 1 {
		return d, &DeliveryError{Code: DeliveryInvalidField, Field: "attemptNumber", Msg: "must be an integer >= 1", Err: err}
	}
	d.AttemptNumber = int(n)

	var ts string
	if err := str("time", false, &ts); err != nil {
		return d, err
	}
	if ts != "" {
		t, err := time.Parse(time.RFC3339Nano, ts)
		if err != nil {
			return d, &DeliveryError{Code: DeliveryInvalidField, Field: "time", Msg: "must be an RFC 3339 timestamp", Err: err}
		}
		d.Time = t.UTC()
	}

	for _, f := range []struct {
		name string
		dst  *string
	}{
		{"dataContentType", &d.DataContentType},
		{"source", &d.Source},
		{"subject", &d.Subject},
		{"correlationId", &d.CorrelationID},
		{"messageGroup", &d.MessageGroup},
		{"clientId", &d.ClientID},
		{"clientCode", &d.ClientCode},
	} {
		if err := str(f.name, false, f.dst); err != nil {
			return d, err
		}
	}

	if raw := m["contextData"]; !isNull(raw) {
		entries, err := parseContextData(raw)
		if err != nil {
			return d, &DeliveryError{Code: DeliveryInvalidField, Field: "contextData", Msg: "must be a list of {key, value} objects with string members", Err: err}
		}
		d.ContextData = entries
	}

	if raw := m["data"]; !isNull(raw) {
		if err := json.Unmarshal(raw, &d.Data); err != nil {
			return d, &DeliveryError{Code: DeliveryInvalidData, Field: "data", Msg: fmt.Sprintf("does not decode into %T", d.Data), Err: err}
		}
	}
	return d, nil
}

// parseContextData decodes contextData strictly: a JSON array whose every
// element is an object with a string key and a string value (json.Unmarshal
// alone would accept a null element or a missing member as "").
func parseContextData(raw json.RawMessage) ([]ContextEntry, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	out := make([]ContextEntry, 0, len(items))
	for i, item := range items {
		var obj map[string]json.RawMessage
		if isNull(item) || json.Unmarshal(item, &obj) != nil {
			return nil, fmt.Errorf("element %d is not an object", i)
		}
		var e ContextEntry
		for _, f := range []struct {
			name string
			dst  *string
		}{{"key", &e.Key}, {"value", &e.Value}} {
			v, ok := obj[f.name]
			if !ok || isNull(v) || json.Unmarshal(v, f.dst) != nil {
				return nil, fmt.Errorf("element %d: %s must be a string", i, f.name)
			}
		}
		out = append(out, e)
	}
	return out, nil
}
