package provider

import (
	"context"
	"log/slog"
)

// Log is the development provider (docs/mail-spec.md 6.5): it writes one
// INFO line per copy and sends nothing. FromEnv refuses it unless
// FC_MAIL_ENVIRONMENT is non-production.
type Log struct{ l *slog.Logger }

// NewLog builds the log provider; a nil logger is slog.Default().
func NewLog(l *slog.Logger) *Log {
	if l == nil {
		l = slog.Default()
	}
	return &Log{l: l}
}

// Name is "log".
func (p *Log) Name() string { return "log" }

// Send logs the copy and answers it sent.
func (p *Log) Send(ctx context.Context, m Message) (Sent, error) {
	p.l.InfoContext(ctx, "mail copy not sent (provider log)",
		"delivery_id", m.DeliveryID,
		"message_id", m.MessageID,
		"recipient", m.Recipient,
		"subject", m.Subject,
		"text", m.Text,
		"html_bytes", len(m.HTML),
	)
	return Sent{ProviderMessageID: "log-" + m.DeliveryID}, nil
}

// RegisterDomain has no records to publish.
func (p *Log) RegisterDomain(context.Context, string) ([]DNSRecord, error) { return nil, nil }

// DomainStatus is always VERIFIED.
func (p *Log) DomainStatus(context.Context, string) (DomainState, error) {
	return DomainVerified, nil
}
