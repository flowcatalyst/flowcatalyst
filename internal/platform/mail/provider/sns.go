package provider

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha1" //nolint:gosec // SNS SignatureVersion 1 is SHA1withRSA; verifying it needs SHA-1.
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// The SNS message types the verifier accepts.
const (
	snsNotification             = "Notification"
	snsSubscriptionConfirmation = "SubscriptionConfirmation"
	snsUnsubscribeConfirmation  = "UnsubscribeConfirmation"
)

// SNSMessage is an SNS HTTP(S) delivery, its members named as SNS sends them.
type SNSMessage struct {
	Type             string `json:"Type"`
	MessageID        string `json:"MessageId"`
	TopicArn         string `json:"TopicArn"`
	Subject          string `json:"Subject"`
	Message          string `json:"Message"`
	Timestamp        string `json:"Timestamp"`
	SignatureVersion string `json:"SignatureVersion"`
	Signature        string `json:"Signature"`
	SigningCertURL   string `json:"SigningCertURL"`
	SubscribeURL     string `json:"SubscribeURL"`
	Token            string `json:"Token"`

	hasSubject bool
}

// SNSVerifier authenticates SES events delivered through SNS
// (docs/mail-spec.md 8.2): the topic must be one of AllowedTopics, and the
// signature must verify with the certificate at SigningCertURL, fetched only
// from an SNS host over https and cached by URL.
type SNSVerifier struct {
	AllowedTopics []string
	HTTP          *http.Client // nil: a client with a 10s timeout

	// certHostAllowed decides which certificate and subscribe URLs are
	// fetched; nil is snsHostAllowed. Tests in this package set it.
	certHostAllowed func(*url.URL) bool

	mu    sync.Mutex
	certs map[string]*x509.Certificate
}

// snsHost is the production rule for SNS certificate and subscribe hosts.
var snsHost = regexp.MustCompile(`^sns\.[a-z0-9-]+\.amazonaws\.com(\.cn)?$`)

// snsHostAllowed admits https URLs on sns.{region}.amazonaws.com(.cn), with
// no port, user or other host.
func snsHostAllowed(u *url.URL) bool {
	return u.Scheme == "https" && u.User == nil && u.Port() == "" && snsHost.MatchString(u.Host)
}

func (v *SNSVerifier) hostAllowed(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("sns: the URL does not parse")
	}
	allowed := v.certHostAllowed
	if allowed == nil {
		allowed = snsHostAllowed
	}
	if !allowed(u) {
		return nil, errors.New("sns: the URL is not on an SNS host over https")
	}
	return u, nil
}

func (v *SNSVerifier) client() *http.Client {
	if v.HTTP != nil {
		return v.HTTP
	}
	return &http.Client{Timeout: 10 * time.Second}
}

// Verify parses an SNS delivery and authenticates it: its type is one this
// verifier handles, its topic is allowed, and its signature (SignatureVersion
// "1", SHA1withRSA, or "2", SHA256withRSA) verifies over the canonical string
// of its type with the certificate at its SigningCertURL.
func (v *SNSVerifier) Verify(ctx context.Context, body []byte) (*SNSMessage, error) {
	var raw struct {
		SNSMessage
		Subject *string `json:"Subject"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, errors.New("sns: the body is not an SNS message")
	}
	m := raw.SNSMessage
	if raw.Subject != nil {
		m.Subject, m.hasSubject = *raw.Subject, true
	}
	switch m.Type {
	case snsNotification, snsSubscriptionConfirmation, snsUnsubscribeConfirmation:
	default:
		return nil, errors.New("sns: unknown message type")
	}
	if !slices.Contains(v.AllowedTopics, m.TopicArn) {
		return nil, errors.New("sns: the topic is not allowed")
	}
	var h crypto.Hash
	switch m.SignatureVersion {
	case "1":
		h = crypto.SHA1
	case "2":
		h = crypto.SHA256
	default:
		return nil, errors.New("sns: unsupported signature version")
	}
	sig, err := base64.StdEncoding.DecodeString(m.Signature)
	if err != nil {
		return nil, errors.New("sns: the signature is not base64")
	}
	cert, err := v.cert(ctx, m.SigningCertURL)
	if err != nil {
		return nil, err
	}
	pub, ok := cert.PublicKey.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("sns: the signing certificate has no RSA key")
	}
	canonical := snsCanonical(&m)
	var digest []byte
	if h == crypto.SHA1 {
		d := sha1.Sum(canonical) //nolint:gosec // SNS SignatureVersion 1.
		digest = d[:]
	} else {
		d := sha256.Sum256(canonical)
		digest = d[:]
	}
	if err := rsa.VerifyPKCS1v15(pub, h, digest, sig); err != nil {
		return nil, errors.New("sns: the signature does not verify")
	}
	return &m, nil
}

// snsCanonical is the string SNS signs: each field as "Key\nValue\n", in the
// documented order for the message's type (Subject only when present).
func snsCanonical(m *SNSMessage) []byte {
	var b strings.Builder
	add := func(k, v string) {
		b.WriteString(k)
		b.WriteByte('\n')
		b.WriteString(v)
		b.WriteByte('\n')
	}
	add("Message", m.Message)
	add("MessageId", m.MessageID)
	if m.Type == snsNotification {
		if m.hasSubject {
			add("Subject", m.Subject)
		}
	} else {
		add("SubscribeURL", m.SubscribeURL)
	}
	add("Timestamp", m.Timestamp)
	if m.Type != snsNotification {
		add("Token", m.Token)
	}
	add("TopicArn", m.TopicArn)
	add("Type", m.Type)
	return []byte(b.String())
}

// cert fetches (once per URL) and parses a signing certificate.
func (v *SNSVerifier) cert(ctx context.Context, rawURL string) (*x509.Certificate, error) {
	u, err := v.hostAllowed(rawURL)
	if err != nil {
		return nil, err
	}
	key := u.String()
	v.mu.Lock()
	c := v.certs[key]
	v.mu.Unlock()
	if c != nil {
		return c, nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, key, nil)
	if err != nil {
		return nil, fmt.Errorf("sns: building the certificate request: %w", err)
	}
	resp, err := v.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("sns: fetching the certificate: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("sns: fetching the certificate: status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, fmt.Errorf("sns: reading the certificate: %w", err)
	}
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, errors.New("sns: the certificate is not PEM")
	}
	c, err = x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("sns: parsing the certificate: %w", err)
	}
	if now := time.Now().UTC(); now.Before(c.NotBefore) || now.After(c.NotAfter) {
		return nil, errors.New("sns: the signing certificate is not valid now")
	}
	v.mu.Lock()
	if v.certs == nil {
		v.certs = make(map[string]*x509.Certificate)
	}
	v.certs[key] = c
	v.mu.Unlock()
	return c, nil
}

// Confirm confirms a verified SubscriptionConfirmation by a GET of its
// SubscribeURL (on an SNS host over https, like the certificate).
func (v *SNSVerifier) Confirm(ctx context.Context, m *SNSMessage) error {
	if m == nil || m.Type != snsSubscriptionConfirmation {
		return errors.New("sns: not a subscription confirmation")
	}
	u, err := v.hostAllowed(m.SubscribeURL)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return fmt.Errorf("sns: building the confirmation: %w", err)
	}
	resp, err := v.client().Do(req)
	if err != nil {
		return fmt.Errorf("sns: confirming the subscription: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("sns: confirming the subscription: status %d", resp.StatusCode)
	}
	return nil
}

type sesRecipient struct {
	EmailAddress string `json:"emailAddress"`
}

type sesEvent struct {
	EventType        string `json:"eventType"`
	NotificationType string `json:"notificationType"`
	Mail             struct {
		Timestamp   string              `json:"timestamp"`
		MessageID   string              `json:"messageId"`
		Destination []string            `json:"destination"`
		Tags        map[string][]string `json:"tags"`
	} `json:"mail"`
	Delivery *struct {
		Timestamp  string   `json:"timestamp"`
		Recipients []string `json:"recipients"`
	} `json:"delivery"`
	Bounce *struct {
		Timestamp         string         `json:"timestamp"`
		BounceType        string         `json:"bounceType"`
		BouncedRecipients []sesRecipient `json:"bouncedRecipients"`
	} `json:"bounce"`
	Complaint *struct {
		Timestamp            string         `json:"timestamp"`
		ComplainedRecipients []sesRecipient `json:"complainedRecipients"`
	} `json:"complaint"`
}

// ParseSESEvent reads a verified Notification's Message, an SES event
// (eventType, or notificationType for identity notifications): Delivery is
// DELIVERED for each delivery recipient; Bounce is BOUNCED for each bounced
// recipient, permanent when bounceType is Permanent; Complaint is COMPLAINED
// for each complained recipient; Reject is BOUNCED not permanent for each
// destination. Any other event is ignored.
func ParseSESEvent(message string) (callbacks []Callback, ignored bool, err error) {
	var e sesEvent
	if err := json.Unmarshal([]byte(message), &e); err != nil {
		return nil, false, errors.New("ses event: the message is not an SES event")
	}
	typ := e.EventType
	if typ == "" {
		typ = e.NotificationType
	}
	var (
		recipients []string
		eventTime  string
		kind       CallbackKind
		permanent  bool
	)
	switch typ {
	case "Delivery":
		kind = CallbackDelivered
		if e.Delivery != nil {
			recipients, eventTime = e.Delivery.Recipients, e.Delivery.Timestamp
		}
	case "Bounce":
		kind = CallbackBounced
		if e.Bounce != nil {
			permanent, eventTime = e.Bounce.BounceType == "Permanent", e.Bounce.Timestamp
			for _, r := range e.Bounce.BouncedRecipients {
				recipients = append(recipients, r.EmailAddress)
			}
		}
	case "Complaint":
		kind = CallbackComplained
		if e.Complaint != nil {
			eventTime = e.Complaint.Timestamp
			for _, r := range e.Complaint.ComplainedRecipients {
				recipients = append(recipients, r.EmailAddress)
			}
		}
	case "Reject":
		kind, recipients = CallbackBounced, e.Mail.Destination
	default:
		return nil, true, nil
	}

	at, err := sesTime(eventTime, e.Mail.Timestamp)
	if err != nil {
		return nil, false, err
	}
	var deliveryID string
	if ids := e.Mail.Tags["fc_delivery_id"]; len(ids) > 0 {
		deliveryID = ids[0]
	}
	for _, r := range recipients {
		if r == "" {
			continue
		}
		callbacks = append(callbacks, Callback{
			Provider:          "ses",
			DeliveryID:        deliveryID,
			ProviderMessageID: e.Mail.MessageID,
			Recipient:         r,
			Kind:              kind,
			Permanent:         permanent,
			At:                at,
		})
	}
	return callbacks, false, nil
}

// sesTime is the event's instant, else the mail's.
func sesTime(event, mail string) (time.Time, error) {
	for _, s := range []string{event, mail} {
		if s == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return time.Time{}, errors.New("ses event: a timestamp is not RFC 3339")
		}
		return t.UTC(), nil
	}
	return time.Time{}, errors.New("ses event: no timestamp")
}
