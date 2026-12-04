package provider

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// SendGridWebhook verifies SendGrid's signed Event Webhook (docs/mail-spec.md
// 8.1): ECDSA P-256 over SHA-256 of the timestamp header followed by the raw
// body.
type SendGridWebhook struct {
	PublicKey *ecdsa.PublicKey
	MaxSkew   time.Duration    // 0 = 10 minutes
	Now       func() time.Time // nil = time.Now
}

// ParseSendGridPublicKey reads the key SendGrid shows for the signed webhook:
// base64 of a DER (PKIX) public key, which must be P-256.
func ParseSendGridPublicKey(b64 string) (*ecdsa.PublicKey, error) {
	der, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(b64), ""))
	if err != nil {
		return nil, errors.New("sendgrid webhook key: not base64")
	}
	pub, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, fmt.Errorf("sendgrid webhook key: %w", err)
	}
	ec, ok := pub.(*ecdsa.PublicKey)
	if !ok || ec.Curve != elliptic.P256() {
		return nil, errors.New("sendgrid webhook key: not an ECDSA P-256 key")
	}
	return ec, nil
}

// Verify checks a callback's signature (the X-Twilio-Email-Event-Webhook-Signature
// header, base64 of an ASN.1 signature) over its timestamp (the
// X-Twilio-Email-Event-Webhook-Timestamp header, unix seconds) and raw body.
// A timestamp further than MaxSkew from the clock is refused.
func (w *SendGridWebhook) Verify(timestamp, signatureB64 string, body []byte) error {
	if w == nil || w.PublicKey == nil {
		return errors.New("sendgrid webhook: no public key")
	}
	ts, err := strconv.ParseInt(strings.TrimSpace(timestamp), 10, 64)
	if err != nil {
		return errors.New("sendgrid webhook: the timestamp is not unix seconds")
	}
	maxSkew := w.MaxSkew
	if maxSkew <= 0 {
		maxSkew = 10 * time.Minute
	}
	now := time.Now
	if w.Now != nil {
		now = w.Now
	}
	if skew := now().Sub(time.Unix(ts, 0)); skew > maxSkew || skew < -maxSkew {
		return errors.New("sendgrid webhook: the timestamp is too far from the clock")
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(signatureB64))
	if err != nil {
		return errors.New("sendgrid webhook: the signature is not base64")
	}
	h := sha256.New()
	h.Write([]byte(timestamp))
	h.Write(body)
	if !ecdsa.VerifyASN1(w.PublicKey, h.Sum(nil), sig) {
		return errors.New("sendgrid webhook: the signature does not verify")
	}
	return nil
}

type sgEvent struct {
	Event        string      `json:"event"`
	Email        string      `json:"email"`
	Timestamp    json.Number `json:"timestamp"`
	SGMessageID  string      `json:"sg_message_id"`
	Type         string      `json:"type"`
	FCDeliveryID any         `json:"fc_delivery_id"`
}

// ParseSendGridEvents reads a verified Event Webhook body (a JSON array of
// events) into callbacks: delivered is DELIVERED; bounce (type "bounce" or
// none) and dropped are BOUNCED permanent, bounce type "blocked" BOUNCED not
// permanent; spamreport is COMPLAINED. Every other event is ignored and
// counted. The delivery id is the custom argument fc_delivery_id (a top-level
// member of each event).
func ParseSendGridEvents(body []byte) (callbacks []Callback, ignored int, err error) {
	var events []sgEvent
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&events); err != nil {
		return nil, 0, errors.New("sendgrid webhook: the body is not a JSON array of events")
	}
	for _, e := range events {
		cb := Callback{
			Provider:          "sendgrid",
			DeliveryID:        stringOf(e.FCDeliveryID),
			ProviderMessageID: e.SGMessageID,
			Recipient:         e.Email,
		}
		if i := strings.IndexByte(cb.ProviderMessageID, '.'); i >= 0 {
			cb.ProviderMessageID = cb.ProviderMessageID[:i]
		}
		if e.Timestamp != "" {
			secs, err := e.Timestamp.Float64()
			if err != nil {
				return nil, 0, errors.New("sendgrid webhook: an event's timestamp is not a number")
			}
			cb.At = time.Unix(int64(secs), 0).UTC()
		}
		switch e.Event {
		case "delivered":
			cb.Kind = CallbackDelivered
		case "bounce":
			switch e.Type {
			case "", "bounce":
				cb.Kind, cb.Permanent = CallbackBounced, true
			case "blocked":
				cb.Kind = CallbackBounced
			default:
				ignored++
				continue
			}
		case "dropped":
			cb.Kind, cb.Permanent = CallbackBounced, true
		case "spamreport":
			cb.Kind = CallbackComplained
		default:
			ignored++
			continue
		}
		callbacks = append(callbacks, cb)
	}
	return callbacks, ignored, nil
}

// stringOf is a custom argument's value as text (an application could not
// set ours, but a number is read as one).
func stringOf(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	default:
		return ""
	}
}
