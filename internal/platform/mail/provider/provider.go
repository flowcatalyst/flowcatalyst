// Package provider is the platform's side of outbound mail: the mail
// providers a delivery is handed to, and the callbacks they send back
// (docs/mail-spec.md sections 6 and 8).
//
// A [Provider] sends one copy of a message to one recipient ([Message] is a
// delivery's copy: one provider call per delivery) and registers the domains
// a sender sends from. Four are built: SendGrid ([NewSendGrid]), Amazon SES
// v2 ([NewSES]), SMTP with TLS required ([NewSMTP]) and the development-only
// log provider ([NewLog]). [FromEnv] builds the configured ones, in the order
// the sender loop tries them (FC_MAIL_PROVIDERS).
//
// A failed send is a [*SendError] whose [ErrorKind] drives failover:
// [Transient] (try the next provider, then later), [Unusable] (this provider
// cannot send it: try the next) and [Refused] (the provider refused the
// recipient for good: no failover, the delivery bounces). The error's text
// never carries an address, a subject or a body.
//
// SES and SMTP send the MIME [BuildMIME] writes: the message's To and Cc
// headers as written, the envelope naming the one recipient, and no header
// beyond the ones the specification lists (no tracking, no custom headers).
//
// Callbacks are authenticated before anything is read: SendGrid's signed
// Event Webhook ([SendGridWebhook.Verify], then [ParseSendGridEvents]) and SES
// events through SNS ([SNSVerifier.Verify], [SNSVerifier.Confirm], then
// [ParseSESEvent]). Each yields [Callback] values naming the delivery by the
// fc_delivery_id the send attached and by the provider's message id.
package provider

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Address is an address with an optional display name.
type Address struct{ Address, Name string }

// Message is one delivery's copy: sent to Recipient alone.
type Message struct {
	DeliveryID      string    // the platform's delivery id (mld_...)
	MessageID       string    // the framework's message id
	From            Address   // the resolved sender
	ReplyTo         string    // optional
	To, Cc          []Address // the header lists as the application wrote them (never Bcc)
	Recipient       string    // the envelope recipient: exactly one address
	Subject         string    // the subject as written
	Text, HTML      string    // at least one non-empty
	Date            time.Time // the Date header
	MessageIDHeader string    // e.g. "<mld_x.0ABC@example.com>"; BuildMIME writes it as is
}

// Sent is a provider's answer to a copy it accepted.
type Sent struct{ ProviderMessageID string }

// ErrorKind says what a failed send means for failover.
type ErrorKind int

const (
	// Transient: a timeout, a 5xx, a throttle. Try the next provider, then later.
	Transient ErrorKind = iota + 1
	// Unusable: this provider cannot send the copy (credentials refused, the
	// sender's domain not verified with it). Try the next provider.
	Unusable
	// Refused: the provider refused the recipient for good. No failover; the
	// delivery is bounced (permanent).
	Refused
)

// String names the kind: "transient", "unusable" or "refused".
func (k ErrorKind) String() string {
	switch k {
	case Transient:
		return "transient"
	case Unusable:
		return "unusable"
	case Refused:
		return "refused"
	default:
		return "unknown"
	}
}

// SendError is a failed send. Code is short SCREAMING_SNAKE (e.g. "SMTP_550",
// "SENDGRID_401", "SES_THROTTLED"); Err is the cause. The text never contains
// an address, a subject or a body: the providers build Err without them.
type SendError struct {
	Kind ErrorKind
	Code string
	Err  error
}

func (e *SendError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("mail send %s (%s)", e.Kind, e.Code)
	}
	return fmt.Sprintf("mail send %s (%s): %v", e.Kind, e.Code, e.Err)
}

func (e *SendError) Unwrap() error { return e.Err }

// KindOf is the kind of a *SendError in err's chain; anything else (nil
// included) is Transient.
func KindOf(err error) ErrorKind {
	var se *SendError
	if errors.As(err, &se) && se.Kind != 0 {
		return se.Kind
	}
	return Transient
}

func sendErr(kind ErrorKind, code string, err error) *SendError {
	return &SendError{Kind: kind, Code: code, Err: err}
}

// DNSRecord is one record a domain's owner publishes for a provider.
type DNSRecord struct {
	Type     string `json:"type"`     // CNAME, TXT, MX
	Name     string `json:"name"`     // the record's name
	Value    string `json:"value"`    // the record's value
	Purpose  string `json:"purpose"`  // e.g. "dkim", "return-path", "ownership"
	Provider string `json:"provider"` // provider name
}

// DomainState is a provider's view of a sending domain.
type DomainState string

// The domain states.
const (
	DomainPending  DomainState = "PENDING"
	DomainVerified DomainState = "VERIFIED"
	DomainFailed   DomainState = "FAILED"
)

// Provider sends a delivery's copy and registers sending domains.
type Provider interface {
	Name() string                                                           // "sendgrid", "ses", "smtp", "log"
	Send(ctx context.Context, m Message) (Sent, error)                      // one copy to one recipient
	RegisterDomain(ctx context.Context, domain string) ([]DNSRecord, error) // idempotent
	DomainStatus(ctx context.Context, domain string) (DomainState, error)
}

// CallbackKind is the outcome a provider reports.
type CallbackKind string

// The callback kinds.
const (
	CallbackDelivered  CallbackKind = "DELIVERED"
	CallbackBounced    CallbackKind = "BOUNCED"
	CallbackComplained CallbackKind = "COMPLAINED"
)

// Callback is one outcome for one recipient, from a provider's callback.
type Callback struct {
	Provider          string
	DeliveryID        string // from SendGrid custom_args fc_delivery_id / SES tag fc_delivery_id; may be ""
	ProviderMessageID string // SendGrid sg_message_id (the part before the first '.'), SES mail.messageId
	Recipient         string
	Kind              CallbackKind
	Permanent         bool // for BOUNCED
	At                time.Time
}
