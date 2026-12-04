package provider

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
)

// Config is the mail providers and callback verifiers the environment
// configures.
type Config struct {
	Providers       []Provider       // in FC_MAIL_PROVIDERS order
	SendGridWebhook *SendGridWebhook // nil when FC_MAIL_SENDGRID_WEBHOOK_PUBLIC_KEY is unset
	SNS             *SNSVerifier     // nil when FC_MAIL_SES_SNS_TOPIC_ARNS is unset
}

const (
	envProduction    = "production"
	envNonProduction = "non-production"
)

// NonProduction reports FC_MAIL_ENVIRONMENT=non-production.
func NonProduction(getenv func(string) string) bool {
	return strings.TrimSpace(getenv("FC_MAIL_ENVIRONMENT")) == envNonProduction
}

// FromEnv builds the configured providers (docs/mail-spec.md 6.6) from
// FC_MAIL_PROVIDERS (a comma list of sendgrid, ses, smtp and log, in the
// order they are tried; unset or empty is no provider, not an error),
// FC_MAIL_ENVIRONMENT ("production", the default, or "non-production"), and
// each named provider's settings: FC_MAIL_SENDGRID_API_KEY and
// FC_MAIL_SENDGRID_BASE_URL; FC_MAIL_SES_REGION and
// FC_MAIL_SES_CONFIGURATION_SET (credentials from the role, never a key);
// FC_MAIL_SMTP_HOST, FC_MAIL_SMTP_PORT, FC_MAIL_SMTP_USERNAME,
// FC_MAIL_SMTP_PASSWORD and FC_MAIL_SMTP_TLS. The callback verifiers come
// from FC_MAIL_SENDGRID_WEBHOOK_PUBLIC_KEY and FC_MAIL_SES_SNS_TOPIC_ARNS (a
// comma list).
//
// It fails on an unknown provider name, a provider named twice, a provider
// named without its configuration (sendgrid without a key, ses without a
// region, smtp without a host), and "log" unless the environment is
// non-production. Its errors name settings, never their values.
func FromEnv(ctx context.Context, getenv func(string) string) (Config, error) {
	return fromEnv(ctx, getenv, NewSES)
}

// fromEnv is FromEnv with the SES constructor given, so tests need no AWS
// configuration.
func fromEnv(ctx context.Context, getenv func(string) string, newSES func(context.Context, SESConfig) (*SES, error)) (Config, error) {
	get := func(k string) string { return strings.TrimSpace(getenv(k)) }

	switch get("FC_MAIL_ENVIRONMENT") {
	case "", envProduction, envNonProduction:
	default:
		return Config{}, errors.New(`mail: FC_MAIL_ENVIRONMENT must be "production" or "non-production"`)
	}

	var cfg Config
	seen := map[string]bool{}
	for name := range strings.SplitSeq(get("FC_MAIL_PROVIDERS"), ",") {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" {
			continue
		}
		if seen[name] {
			return Config{}, fmt.Errorf("mail: FC_MAIL_PROVIDERS names %q twice", name)
		}
		seen[name] = true
		p, err := providerFromEnv(ctx, name, get, newSES)
		if err != nil {
			return Config{}, err
		}
		cfg.Providers = append(cfg.Providers, p)
	}

	if key := get("FC_MAIL_SENDGRID_WEBHOOK_PUBLIC_KEY"); key != "" {
		pub, err := ParseSendGridPublicKey(key)
		if err != nil {
			return Config{}, fmt.Errorf("mail: FC_MAIL_SENDGRID_WEBHOOK_PUBLIC_KEY: %w", err)
		}
		cfg.SendGridWebhook = &SendGridWebhook{PublicKey: pub}
	}
	if arns := splitList(get("FC_MAIL_SES_SNS_TOPIC_ARNS")); len(arns) > 0 {
		cfg.SNS = &SNSVerifier{AllowedTopics: arns}
	}
	return cfg, nil
}

func providerFromEnv(ctx context.Context, name string, get func(string) string, newSES func(context.Context, SESConfig) (*SES, error)) (Provider, error) {
	switch name {
	case "sendgrid":
		if get("FC_MAIL_SENDGRID_API_KEY") == "" {
			return nil, errors.New("mail: sendgrid is named without FC_MAIL_SENDGRID_API_KEY")
		}
		p, err := NewSendGrid(SendGridConfig{APIKey: get("FC_MAIL_SENDGRID_API_KEY"), BaseURL: get("FC_MAIL_SENDGRID_BASE_URL")})
		if err != nil {
			return nil, fmt.Errorf("mail: %w", err)
		}
		return p, nil
	case "ses":
		region := get("FC_MAIL_SES_REGION")
		if region == "" {
			return nil, errors.New("mail: ses is named without FC_MAIL_SES_REGION")
		}
		p, err := newSES(ctx, SESConfig{Region: region, ConfigurationSet: get("FC_MAIL_SES_CONFIGURATION_SET")})
		if err != nil {
			return nil, fmt.Errorf("mail: %w", err)
		}
		return p, nil
	case "smtp":
		if get("FC_MAIL_SMTP_HOST") == "" {
			return nil, errors.New("mail: smtp is named without FC_MAIL_SMTP_HOST")
		}
		var port int
		if v := get("FC_MAIL_SMTP_PORT"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil {
				return nil, errors.New("mail: FC_MAIL_SMTP_PORT is not a number")
			}
			port = n
		}
		p, err := NewSMTP(SMTPConfig{
			Host:     get("FC_MAIL_SMTP_HOST"),
			Port:     port,
			Username: get("FC_MAIL_SMTP_USERNAME"),
			Password: get("FC_MAIL_SMTP_PASSWORD"),
			TLS:      get("FC_MAIL_SMTP_TLS"),
		})
		if err != nil {
			return nil, fmt.Errorf("mail: %w", err)
		}
		return p, nil
	case "log":
		if !NonProduction(get) {
			return nil, errors.New("mail: the log provider is refused unless FC_MAIL_ENVIRONMENT is non-production")
		}
		return NewLog(slog.Default()), nil
	default:
		return nil, fmt.Errorf("mail: FC_MAIL_PROVIDERS names an unknown provider %q (sendgrid, ses, smtp or log)", name)
	}
}

func splitList(s string) []string {
	var out []string
	for v := range strings.SplitSeq(s, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}
