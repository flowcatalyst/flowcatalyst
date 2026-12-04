package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	sendGridDefaultBaseURL = "https://api.sendgrid.com"
	// maxResponseBytes bounds what is read of a provider's answer.
	maxResponseBytes = 1 << 20
)

// SendGridConfig configures the SendGrid provider.
type SendGridConfig struct {
	BaseURL string       // default https://api.sendgrid.com
	APIKey  string       // required
	HTTP    *http.Client // nil: a client with a 30s timeout
}

// SendGrid sends through SendGrid's v3 Mail Send API (docs/mail-spec.md 6.2).
type SendGrid struct {
	base string
	key  string
	http *http.Client
}

// NewSendGrid builds the SendGrid provider. The API key is required.
func NewSendGrid(cfg SendGridConfig) (*SendGrid, error) {
	if cfg.APIKey == "" {
		return nil, errors.New("sendgrid: no API key")
	}
	base := strings.TrimRight(cfg.BaseURL, "/")
	if base == "" {
		base = sendGridDefaultBaseURL
	}
	u, err := url.Parse(base)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, errors.New("sendgrid: the base URL is not an absolute URL")
	}
	hc := cfg.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return &SendGrid{base: base, key: cfg.APIKey, http: hc}, nil
}

// Name is "sendgrid".
func (s *SendGrid) Name() string { return "sendgrid" }

type sgAddress struct {
	Email string `json:"email"`
	Name  string `json:"name,omitempty"`
}

type sgPersonalization struct {
	To         []sgAddress       `json:"to"`
	CustomArgs map[string]string `json:"custom_args"`
}

type sgContent struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

type sgEnable struct {
	Enable bool `json:"enable"`
}

type sgClickTracking struct {
	Enable     bool `json:"enable"`
	EnableText bool `json:"enable_text"`
}

type sgTracking struct {
	ClickTracking sgClickTracking `json:"click_tracking"`
	OpenTracking  sgEnable        `json:"open_tracking"`
}

type sgMail struct {
	Personalizations []sgPersonalization `json:"personalizations"`
	From             sgAddress           `json:"from"`
	ReplyTo          *sgAddress          `json:"reply_to,omitempty"`
	Subject          string              `json:"subject"`
	Content          []sgContent         `json:"content"`
	TrackingSettings sgTracking          `json:"tracking_settings"`
}

// recipientName is the display name the application gave the recipient in
// its To or Cc list, if any.
func recipientName(m Message) string {
	for _, a := range slices.Concat(m.To, m.Cc) {
		if strings.EqualFold(a.Address, m.Recipient) {
			return a.Name
		}
	}
	return ""
}

// Send posts one copy to /v3/mail/send, addressed To the recipient alone,
// with click and open tracking off.
func (s *SendGrid) Send(ctx context.Context, m Message) (Sent, error) {
	if m.Recipient == "" || m.From.Address == "" || (m.Text == "" && m.HTML == "") {
		return Sent{}, sendErr(Unusable, "SENDGRID_INVALID_MESSAGE", errors.New("sendgrid: the copy lacks a recipient, a sender or a body"))
	}
	body := sgMail{
		Personalizations: []sgPersonalization{{
			To:         []sgAddress{{Email: m.Recipient, Name: recipientName(m)}},
			CustomArgs: map[string]string{"fc_delivery_id": m.DeliveryID, "fc_message_id": m.MessageID},
		}},
		From:    sgAddress{Email: m.From.Address, Name: m.From.Name},
		Subject: m.Subject,
	}
	if m.ReplyTo != "" {
		body.ReplyTo = &sgAddress{Email: m.ReplyTo}
	}
	if m.Text != "" {
		body.Content = append(body.Content, sgContent{Type: "text/plain", Value: m.Text})
	}
	if m.HTML != "" {
		body.Content = append(body.Content, sgContent{Type: "text/html", Value: m.HTML})
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return Sent{}, sendErr(Unusable, "SENDGRID_INVALID_MESSAGE", errors.New("sendgrid: the copy does not encode as JSON"))
	}

	status, header, resp, err := s.do(ctx, http.MethodPost, "/v3/mail/send", raw)
	if err != nil {
		return Sent{}, sendErr(Transient, "SENDGRID_TRANSPORT", err)
	}
	code := "SENDGRID_" + strconv.Itoa(status)
	cause := fmt.Errorf("sendgrid: status %d", status)
	switch {
	case status >= 200 && status < 300:
		return Sent{ProviderMessageID: header.Get("X-Message-Id")}, nil
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return Sent{}, sendErr(Unusable, code, cause)
	case status == http.StatusBadRequest:
		if fields := sendGridErrorFields(resp); slices.ContainsFunc(fields, namesRecipient) {
			return Sent{}, sendErr(Refused, code, fmt.Errorf("sendgrid: status 400 on %s", strings.Join(fields, ", ")))
		}
		return Sent{}, sendErr(Unusable, code, cause)
	case status == http.StatusTooManyRequests || status >= 500:
		return Sent{}, sendErr(Transient, code, cause)
	case status >= 400:
		return Sent{}, sendErr(Unusable, code, cause)
	default:
		return Sent{}, sendErr(Transient, code, cause)
	}
}

// sendGridErrorFields are the "field" members of a SendGrid error body
// (`{"errors":[{"message","field","help"}]}`). Only the field names are
// kept: a message can quote an address.
func sendGridErrorFields(body []byte) []string {
	var e struct {
		Errors []struct {
			Field *string `json:"field"`
		} `json:"errors"`
	}
	if json.Unmarshal(body, &e) != nil {
		return nil
	}
	var fields []string
	for _, x := range e.Errors {
		if x.Field != nil && *x.Field != "" {
			fields = append(fields, *x.Field)
		}
	}
	return fields
}

// namesRecipient reports whether a SendGrid error field is the recipient's
// (a path segment "to", as in personalizations.0.to.0.email; reply_to is not).
func namesRecipient(field string) bool {
	segs := strings.FieldsFunc(field, func(r rune) bool { return r == '.' || r == '[' || r == ']' })
	return slices.Contains(segs, "to")
}

// do sends one request and reads (a bounded part of) the answer. Its errors
// are transport errors and carry no key.
func (s *SendGrid) do(ctx context.Context, method, path string, body []byte) (int, http.Header, []byte, error) {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.base+path, r)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("sendgrid: building the request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+s.key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("sendgrid: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return 0, nil, nil, fmt.Errorf("sendgrid: reading the answer: %w", err)
	}
	return resp.StatusCode, resp.Header, data, nil
}

// sgDomain is a SendGrid authenticated domain ("whitelabel" in the API).
type sgDomain struct {
	ID     int64                    `json:"id"`
	Domain string                   `json:"domain"`
	Valid  bool                     `json:"valid"`
	DNS    map[string]sgDomainEntry `json:"dns"`
}

type sgDomainEntry struct {
	Host  string `json:"host"`
	Type  string `json:"type"`
	Data  string `json:"data"`
	Valid bool   `json:"valid"`
}

// RegisterDomain authenticates the domain with SendGrid (automatic security:
// CNAME records) and answers the records to publish. A domain SendGrid holds
// already is looked up instead.
func (s *SendGrid) RegisterDomain(ctx context.Context, domain string) ([]DNSRecord, error) {
	raw, err := json.Marshal(map[string]any{"domain": domain, "automatic_security": true})
	if err != nil {
		return nil, fmt.Errorf("sendgrid: %w", err)
	}
	status, _, resp, err := s.do(ctx, http.MethodPost, "/v3/whitelabel/domains", raw)
	if err != nil {
		return nil, err
	}
	var d *sgDomain
	switch {
	case status >= 200 && status < 300:
		d = new(sgDomain)
		if err := json.Unmarshal(resp, d); err != nil {
			return nil, fmt.Errorf("sendgrid: decoding the domain: %w", err)
		}
	case status == http.StatusBadRequest || status == http.StatusConflict:
		// Most likely "already exists": use the one SendGrid has.
		d, err = s.findDomain(ctx, domain)
		if err != nil {
			return nil, err
		}
		if d == nil {
			return nil, fmt.Errorf("sendgrid: registering the domain: status %d", status)
		}
	default:
		return nil, fmt.Errorf("sendgrid: registering the domain: status %d", status)
	}
	return sendGridRecords(d), nil
}

// sendGridRecords turns a domain's dns object into records, in key order.
func sendGridRecords(d *sgDomain) []DNSRecord {
	keys := make([]string, 0, len(d.DNS))
	for k := range d.DNS {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	records := make([]DNSRecord, 0, len(keys))
	for _, k := range keys {
		e := d.DNS[k]
		if e.Host == "" || e.Data == "" {
			continue
		}
		records = append(records, DNSRecord{
			Type:     strings.ToUpper(e.Type),
			Name:     e.Host,
			Value:    e.Data,
			Purpose:  sendGridPurpose(k),
			Provider: "sendgrid",
		})
	}
	return records
}

func sendGridPurpose(key string) string {
	switch {
	case key == "mail_cname" || key == "mail_server":
		return "return-path"
	case strings.HasPrefix(key, "dkim"):
		return "dkim"
	case strings.Contains(key, "spf"):
		return "spf"
	default:
		return key
	}
}

// findDomain looks a domain up by name; nil when SendGrid does not hold it.
func (s *SendGrid) findDomain(ctx context.Context, domain string) (*sgDomain, error) {
	status, _, resp, err := s.do(ctx, http.MethodGet, "/v3/whitelabel/domains?domain="+url.QueryEscape(domain), nil)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, nil
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("sendgrid: looking the domain up: status %d", status)
	}
	var ds []sgDomain
	if err := json.Unmarshal(resp, &ds); err != nil {
		return nil, fmt.Errorf("sendgrid: decoding the domains: %w", err)
	}
	for i := range ds {
		if strings.EqualFold(ds[i].Domain, domain) {
			return &ds[i], nil
		}
	}
	return nil, nil
}

// DomainStatus asks SendGrid to validate the domain: VERIFIED when it is
// valid, PENDING otherwise (and when SendGrid does not hold it).
func (s *SendGrid) DomainStatus(ctx context.Context, domain string) (DomainState, error) {
	d, err := s.findDomain(ctx, domain)
	if err != nil {
		return "", err
	}
	if d == nil {
		return DomainPending, nil
	}
	status, _, resp, err := s.do(ctx, http.MethodPost, "/v3/whitelabel/domains/"+strconv.FormatInt(d.ID, 10)+"/validate", nil)
	if err != nil {
		return "", err
	}
	if status < 200 || status >= 300 {
		return "", fmt.Errorf("sendgrid: validating the domain: status %d", status)
	}
	var v struct {
		Valid bool `json:"valid"`
	}
	if err := json.Unmarshal(resp, &v); err != nil {
		return "", fmt.Errorf("sendgrid: decoding the validation: %w", err)
	}
	if v.Valid {
		return DomainVerified, nil
	}
	return DomainPending, nil
}
