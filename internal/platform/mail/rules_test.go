package mail

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestFingerprintSeparatesFields(t *testing.T) {
	a := Fingerprint("shop", "clt_1", "shop:a:b:c", "zoe@example.com", "Hi", "t", "h")
	assert.Len(t, a, 32)
	assert.Equal(t, a, Fingerprint("shop", "clt_1", "shop:a:b:c", "zoe@example.com", "Hi", "t", "h"))
	// the same bytes split differently between fields
	assert.NotEqual(t, a, Fingerprint("shop", "clt_1", "shop:a:b:c", "zoe@example.com", "Hit", "", "h"))
	assert.NotEqual(t, a, Fingerprint("shop", "", "shop:a:b:c", "zoe@example.com", "Hi", "t", "h"))
}

func TestCheckAddress(t *testing.T) {
	for _, ok := range []string{"zoe@example.com", "a.b+c@mail.example.co.uk"} {
		assert.NoError(t, CheckAddress(ok), ok)
	}
	for _, bad := range []string{
		"", "zoe", "zoe@example", "zoe@@example.com", "zoe @example.com", "zoe@example..com",
		"<zoe@example.com>", "zoé@example.com", "zoe@example.com\r\nBcc: x@example.com", string(make([]byte, 65)) + "@example.com",
	} {
		assert.Error(t, CheckAddress(bad), bad)
	}
}

func TestCheckTextAndSenderCode(t *testing.T) {
	assert.NoError(t, CheckText("Facture n° 12", 255))
	assert.Error(t, CheckText("a\nb", 255))
	assert.Error(t, CheckText("abc", 2))
	assert.True(t, SenderCodeValid("billing-2"))
	assert.False(t, SenderCodeValid("Billing"))
	assert.False(t, SenderCodeValid("2billing"))
	assert.False(t, SenderCodeValid(""))
}

func TestBackoff(t *testing.T) {
	assert.Equal(t, 30*time.Second, Backoff(1))
	assert.Equal(t, time.Minute, Backoff(2))
	assert.Equal(t, 4*time.Minute, Backoff(4))
	assert.Equal(t, 30*time.Minute, Backoff(20))
}

func TestLoadConfig(t *testing.T) {
	env := map[string]string{
		"FC_MAIL_ENVIRONMENT": "non-production", "FC_MAIL_SANDBOX_ALLOW": " Zoe@Example.com, @allowed.example.com ,",
		"FC_MAIL_RETENTION_DAYS": "10", "FC_MAIL_BODY_RETENTION_DAYS": "0", "FC_MAIL_SEND_INTERVAL": "nonsense",
	}
	c := LoadConfig(func(k string) string { return env[k] })
	assert.True(t, c.NonProduction)
	assert.Equal(t, MinRetentionDays, c.RetentionDays)
	assert.Equal(t, 0, c.BodyRetentionDays)
	assert.Equal(t, DefaultSendInterval, c.SendInterval)
	assert.True(t, c.SandboxAdmits("zoe@example.com"))
	assert.True(t, c.SandboxAdmits("x@allowed.example.com"))
	assert.False(t, c.SandboxAdmits("x@sub.allowed.example.com"))
	d := LoadConfig(func(string) string { return "" })
	assert.False(t, d.NonProduction)
	assert.Equal(t, DefaultRetentionDays, d.RetentionDays)
	assert.Equal(t, DefaultBodyRetention, d.BodyRetentionDays)
}
