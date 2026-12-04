package provider

import (
	"context"
	"crypto/ecdsa"
	"encoding/base64"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// fakeNewSES builds the SES provider over a fake client, recording its
// configuration.
func fakeNewSES(got *SESConfig) func(context.Context, SESConfig) (*SES, error) {
	return func(ctx context.Context, cfg SESConfig) (*SES, error) {
		*got = cfg
		cfg.Client = &fakeSES{}
		return NewSES(ctx, cfg)
	}
}

func names(ps []Provider) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.Name()
	}
	return out
}

func TestFromEnvProviders(t *testing.T) {
	t.Parallel()
	_, pubB64 := newWebhookKey(t)
	var sesCfg SESConfig
	cfg, err := fromEnv(context.Background(), envOf(map[string]string{
		"FC_MAIL_PROVIDERS":                   " sendgrid, ses ,smtp,log ",
		"FC_MAIL_ENVIRONMENT":                 "non-production",
		"FC_MAIL_SENDGRID_API_KEY":            "test-key",
		"FC_MAIL_SENDGRID_BASE_URL":           "http://127.0.0.1:9",
		"FC_MAIL_SENDGRID_WEBHOOK_PUBLIC_KEY": pubB64,
		"FC_MAIL_SES_REGION":                  "eu-west-1",
		"FC_MAIL_SES_CONFIGURATION_SET":       "mail-events",
		"FC_MAIL_SES_SNS_TOPIC_ARNS":          "arn:aws:sns:eu-west-1:000000000000:a, arn:aws:sns:eu-west-1:000000000000:b",
		"FC_MAIL_SMTP_HOST":                   "smtp.example.com",
		"FC_MAIL_SMTP_PORT":                   "465",
		"FC_MAIL_SMTP_USERNAME":               "mailer",
		"FC_MAIL_SMTP_PASSWORD":               "test-password",
		"FC_MAIL_SMTP_TLS":                    "implicit",
	}), fakeNewSES(&sesCfg))
	require.NoError(t, err)
	assert.Equal(t, []string{"sendgrid", "ses", "smtp", "log"}, names(cfg.Providers))

	sg := cfg.Providers[0].(*SendGrid)
	assert.Equal(t, "http://127.0.0.1:9", sg.base)
	assert.Equal(t, "test-key", sg.key)
	assert.Equal(t, SESConfig{Region: "eu-west-1", ConfigurationSet: "mail-events"}, sesCfg)
	smtpP := cfg.Providers[2].(*SMTP)
	assert.Equal(t, "smtp.example.com:465", smtpP.addr)
	assert.True(t, smtpP.implicit)
	assert.Equal(t, "mailer", smtpP.user)

	require.NotNil(t, cfg.SendGridWebhook)
	assert.IsType(t, &ecdsa.PublicKey{}, cfg.SendGridWebhook.PublicKey)
	require.NotNil(t, cfg.SNS)
	assert.Equal(t, []string{"arn:aws:sns:eu-west-1:000000000000:a", "arn:aws:sns:eu-west-1:000000000000:b"}, cfg.SNS.AllowedTopics)
}

func TestFromEnvNothing(t *testing.T) {
	t.Parallel()
	cfg, err := FromEnv(context.Background(), envOf(nil))
	require.NoError(t, err)
	assert.Empty(t, cfg.Providers)
	assert.Nil(t, cfg.SendGridWebhook)
	assert.Nil(t, cfg.SNS)
}

func TestFromEnvRefuses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		env  map[string]string
	}{
		{"unknown provider", map[string]string{"FC_MAIL_PROVIDERS": "postmark"}},
		{"named twice", map[string]string{"FC_MAIL_PROVIDERS": "smtp,smtp", "FC_MAIL_SMTP_HOST": "smtp.example.com"}},
		{"sendgrid without key", map[string]string{"FC_MAIL_PROVIDERS": "sendgrid"}},
		{"ses without region", map[string]string{"FC_MAIL_PROVIDERS": "ses"}},
		{"smtp without host", map[string]string{"FC_MAIL_PROVIDERS": "smtp"}},
		{"smtp port not a number", map[string]string{"FC_MAIL_PROVIDERS": "smtp", "FC_MAIL_SMTP_HOST": "h", "FC_MAIL_SMTP_PORT": "x"}},
		{"smtp bad tls", map[string]string{"FC_MAIL_PROVIDERS": "smtp", "FC_MAIL_SMTP_HOST": "h", "FC_MAIL_SMTP_TLS": "none"}},
		{"log in production by default", map[string]string{"FC_MAIL_PROVIDERS": "log"}},
		{"log in production", map[string]string{"FC_MAIL_PROVIDERS": "log", "FC_MAIL_ENVIRONMENT": "production"}},
		{"unknown environment", map[string]string{"FC_MAIL_ENVIRONMENT": "staging"}},
		{"bad webhook key", map[string]string{"FC_MAIL_SENDGRID_WEBHOOK_PUBLIC_KEY": base64.StdEncoding.EncodeToString([]byte("test-not-a-key"))}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var sesCfg SESConfig
			_, err := fromEnv(context.Background(), envOf(tc.env), fakeNewSES(&sesCfg))
			require.Error(t, err)
			for k, v := range tc.env {
				if k == "FC_MAIL_SENDGRID_API_KEY" || k == "FC_MAIL_SMTP_PASSWORD" {
					assert.NotContains(t, err.Error(), v)
				}
			}
		})
	}
}

func TestFromEnvSESConstructorError(t *testing.T) {
	t.Parallel()
	_, err := fromEnv(context.Background(), envOf(map[string]string{"FC_MAIL_PROVIDERS": "ses", "FC_MAIL_SES_REGION": "eu-west-1"}),
		func(context.Context, SESConfig) (*SES, error) { return nil, errors.New("no AWS configuration") })
	require.Error(t, err)
}

func TestNonProduction(t *testing.T) {
	t.Parallel()
	assert.True(t, NonProduction(envOf(map[string]string{"FC_MAIL_ENVIRONMENT": "non-production"})))
	assert.False(t, NonProduction(envOf(map[string]string{"FC_MAIL_ENVIRONMENT": "production"})))
	assert.False(t, NonProduction(envOf(nil)))
}
