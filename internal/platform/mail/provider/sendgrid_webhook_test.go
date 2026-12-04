package provider

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newWebhookKey(t *testing.T) (*ecdsa.PrivateKey, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	return key, base64.StdEncoding.EncodeToString(der)
}

func signWebhook(t *testing.T, key *ecdsa.PrivateKey, ts string, body []byte) string {
	t.Helper()
	digest := sha256.Sum256(append([]byte(ts), body...))
	sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(sig)
}

func TestParseSendGridPublicKey(t *testing.T) {
	t.Parallel()
	key, b64 := newWebhookKey(t)
	pub, err := ParseSendGridPublicKey(b64)
	require.NoError(t, err)
	assert.True(t, pub.Equal(&key.PublicKey))

	_, err = ParseSendGridPublicKey("not base64!")
	require.Error(t, err)
	_, err = ParseSendGridPublicKey(base64.StdEncoding.EncodeToString([]byte("not a key")))
	require.Error(t, err)

	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(&p384.PublicKey)
	require.NoError(t, err)
	_, err = ParseSendGridPublicKey(base64.StdEncoding.EncodeToString(der))
	require.Error(t, err, "P-384 is refused")

	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	der, err = x509.MarshalPKIXPublicKey(&rsaKey.PublicKey)
	require.NoError(t, err)
	_, err = ParseSendGridPublicKey(base64.StdEncoding.EncodeToString(der))
	require.Error(t, err, "RSA is refused")
}

func TestSendGridWebhookVerify(t *testing.T) {
	t.Parallel()
	key, b64 := newWebhookKey(t)
	pub, err := ParseSendGridPublicKey(b64)
	require.NoError(t, err)
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	w := &SendGridWebhook{PublicKey: pub, Now: func() time.Time { return now }}
	body := []byte(`[{"event":"delivered"}]`)
	ts := strconv.FormatInt(now.Add(-time.Minute).Unix(), 10)
	sig := signWebhook(t, key, ts, body)

	require.NoError(t, w.Verify(ts, sig, body))

	otherKey, _ := newWebhookKey(t)
	old := strconv.FormatInt(now.Add(-11*time.Minute).Unix(), 10)
	future := strconv.FormatInt(now.Add(11*time.Minute).Unix(), 10)
	for _, tc := range []struct {
		name, ts, sig string
		body          []byte
	}{
		{"body changed", ts, sig, []byte(`[{"event":"bounce"}]`)},
		{"timestamp changed", strconv.FormatInt(now.Unix(), 10), sig, body},
		{"other key", ts, signWebhook(t, otherKey, ts, body), body},
		{"too old", old, signWebhook(t, key, old, body), body},
		{"too far ahead", future, signWebhook(t, key, future, body), body},
		{"timestamp not a number", "soon", sig, body},
		{"signature not base64", ts, "!!", body},
		{"signature empty", ts, "", body},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Error(t, w.Verify(tc.ts, tc.sig, tc.body))
		})
	}

	t.Run("max skew", func(t *testing.T) {
		t.Parallel()
		wide := &SendGridWebhook{PublicKey: pub, MaxSkew: time.Hour, Now: func() time.Time { return now }}
		require.NoError(t, wide.Verify(old, signWebhook(t, key, old, body), body))
	})
	t.Run("no key", func(t *testing.T) {
		t.Parallel()
		require.Error(t, (&SendGridWebhook{}).Verify(ts, sig, body))
		var nilHook *SendGridWebhook
		require.Error(t, nilHook.Verify(ts, sig, body))
	})
}

func TestParseSendGridEvents(t *testing.T) {
	t.Parallel()
	body := []byte(`[
		{"email":"ann@example.org","timestamp":1764842400,"event":"delivered","sg_message_id":"abc123.filter0001.16648.5515E0B88.0","fc_delivery_id":"mld_1","fc_message_id":"msg_1"},
		{"email":"bob@example.org","timestamp":1764842401,"event":"bounce","type":"bounce","sg_message_id":"def","fc_delivery_id":"mld_2"},
		{"email":"carol@example.org","timestamp":1764842402,"event":"bounce","type":"blocked","sg_message_id":"ghi.x","fc_delivery_id":"mld_3"},
		{"email":"dan@example.org","timestamp":1764842403,"event":"bounce","sg_message_id":"jkl.x"},
		{"email":"eve@example.org","timestamp":1764842404,"event":"dropped","sg_message_id":"mno.x","fc_delivery_id":"mld_5"},
		{"email":"fay@example.org","timestamp":1764842405,"event":"spamreport","sg_message_id":"pqr.x","fc_delivery_id":"mld_6"},
		{"email":"gus@example.org","timestamp":1764842406,"event":"processed","sg_message_id":"stu.x"},
		{"email":"gus@example.org","timestamp":1764842407,"event":"deferred"},
		{"email":"gus@example.org","timestamp":1764842408,"event":"open"},
		{"email":"gus@example.org","timestamp":1764842409,"event":"click"},
		{"email":"gus@example.org","timestamp":1764842410,"event":"unsubscribe"}
	]`)
	got, ignored, err := ParseSendGridEvents(body)
	require.NoError(t, err)
	assert.Equal(t, 5, ignored)
	at := func(s int64) time.Time { return time.Unix(s, 0).UTC() }
	assert.Equal(t, []Callback{
		{Provider: "sendgrid", DeliveryID: "mld_1", ProviderMessageID: "abc123", Recipient: "ann@example.org", Kind: CallbackDelivered, At: at(1764842400)},
		{Provider: "sendgrid", DeliveryID: "mld_2", ProviderMessageID: "def", Recipient: "bob@example.org", Kind: CallbackBounced, Permanent: true, At: at(1764842401)},
		{Provider: "sendgrid", DeliveryID: "mld_3", ProviderMessageID: "ghi", Recipient: "carol@example.org", Kind: CallbackBounced, At: at(1764842402)},
		{Provider: "sendgrid", ProviderMessageID: "jkl", Recipient: "dan@example.org", Kind: CallbackBounced, Permanent: true, At: at(1764842403)},
		{Provider: "sendgrid", DeliveryID: "mld_5", ProviderMessageID: "mno", Recipient: "eve@example.org", Kind: CallbackBounced, Permanent: true, At: at(1764842404)},
		{Provider: "sendgrid", DeliveryID: "mld_6", ProviderMessageID: "pqr", Recipient: "fay@example.org", Kind: CallbackComplained, At: at(1764842405)},
	}, got)

	_, _, err = ParseSendGridEvents([]byte(`{"event":"delivered"}`))
	require.Error(t, err)
	_, _, err = ParseSendGridEvents([]byte(`[{"event":"delivered","timestamp":"soon"}]`))
	require.Error(t, err)
}
