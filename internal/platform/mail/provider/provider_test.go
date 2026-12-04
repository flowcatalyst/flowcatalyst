package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestErrorKind(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "transient", Transient.String())
	assert.Equal(t, "unusable", Unusable.String())
	assert.Equal(t, "refused", Refused.String())
	assert.Equal(t, "unknown", ErrorKind(0).String())

	cause := errors.New("status 550")
	err := fmt.Errorf("sending: %w", &SendError{Kind: Refused, Code: "SMTP_550", Err: cause})
	assert.Equal(t, Refused, KindOf(err))
	require.ErrorIs(t, err, cause)
	assert.Equal(t, "sending: mail send refused (SMTP_550): status 550", err.Error())
	assert.Equal(t, "mail send unusable (X)", (&SendError{Kind: Unusable, Code: "X"}).Error())

	assert.Equal(t, Transient, KindOf(errors.New("other")))
	assert.Equal(t, Transient, KindOf(nil))
	assert.Equal(t, Transient, KindOf(&SendError{Code: "NO_KIND"}))
}

func TestProvidersImplementProvider(t *testing.T) {
	t.Parallel()
	var _ Provider = (*SendGrid)(nil)
	var _ Provider = (*SES)(nil)
	var _ Provider = (*SMTP)(nil)
	var _ Provider = (*Log)(nil)
}

func TestLogProvider(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	p := NewLog(slog.New(slog.NewJSONHandler(&buf, nil)))
	assert.Equal(t, "log", p.Name())

	sent, err := p.Send(context.Background(), testMessage())
	require.NoError(t, err)
	assert.Equal(t, "log-mld_0ABC", sent.ProviderMessageID)

	var line map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &line))
	assert.Equal(t, "INFO", line["level"])
	assert.Equal(t, "mail copy not sent (provider log)", line["msg"])
	assert.Equal(t, "mld_0ABC", line["delivery_id"])
	assert.Equal(t, "msg_0DEF", line["message_id"])
	assert.Equal(t, "ann@example.org", line["recipient"])
	assert.Equal(t, "Your order", line["subject"])
	assert.Equal(t, "Hello Ann\nYour order is on its way.", line["text"])
	assert.InDelta(t, float64(len("<p>Hello Ann</p>")), line["html_bytes"], 0)

	records, err := p.RegisterDomain(context.Background(), "example.com")
	require.NoError(t, err)
	assert.Empty(t, records)
	state, err := p.DomainStatus(context.Background(), "example.com")
	require.NoError(t, err)
	assert.Equal(t, DomainVerified, state)

	assert.NotNil(t, NewLog(nil).l)
}

func TestDNSRecordJSON(t *testing.T) {
	t.Parallel()
	b, err := json.Marshal(DNSRecord{Type: "CNAME", Name: "n", Value: "v", Purpose: "dkim", Provider: "ses"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"type":"CNAME","name":"n","value":"v","purpose":"dkim","provider":"ses"}`, string(b))
}
