package provider

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1" //nolint:gosec // SNS SignatureVersion 1 is SHA1withRSA.
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testTopic = "arn:aws:sns:eu-west-1:000000000000:mail-events"

// snsFixture serves a signing certificate (and a subscribe endpoint) from
// an httptest TLS server, and a verifier that trusts that server.
type snsFixture struct {
	cert       testCert
	srv        *httptest.Server
	certFetch  atomic.Int32
	subscribed atomic.Int32
	verifier   *SNSVerifier
}

func newSNSFixture(t *testing.T) *snsFixture {
	t.Helper()
	f := &snsFixture{cert: newTestCert(t)}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/SimpleNotificationService-test.pem":
			f.certFetch.Add(1)
			_, _ = w.Write(f.cert.pem)
		case "/subscribe":
			if r.URL.Query().Get("Token") == "tok" {
				f.subscribed.Add(1)
				_, _ = w.Write([]byte("<ConfirmSubscriptionResponse/>"))
				return
			}
			w.WriteHeader(http.StatusBadRequest)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(f.srv.Close)
	srvURL, err := url.Parse(f.srv.URL)
	require.NoError(t, err)
	f.verifier = &SNSVerifier{
		AllowedTopics: []string{"arn:aws:sns:eu-west-1:000000000000:other", testTopic},
		HTTP:          f.srv.Client(),
		certHostAllowed: func(u *url.URL) bool {
			return u.Scheme == "https" && u.Host == srvURL.Host
		},
	}
	return f
}

func (f *snsFixture) certURL() string { return f.srv.URL + "/SimpleNotificationService-test.pem" }

// signed returns the JSON of m signed with the fixture's key.
func (f *snsFixture) signed(t *testing.T, m map[string]string) []byte {
	t.Helper()
	msg := &SNSMessage{
		Type: m["Type"], MessageID: m["MessageId"], TopicArn: m["TopicArn"], Message: m["Message"],
		Timestamp: m["Timestamp"], SubscribeURL: m["SubscribeURL"], Token: m["Token"],
	}
	if s, ok := m["Subject"]; ok {
		msg.Subject, msg.hasSubject = s, true
	}
	canonical := snsCanonical(msg)
	var sig []byte
	var err error
	if m["SignatureVersion"] == "1" {
		d := sha1.Sum(canonical) //nolint:gosec // SNS SignatureVersion 1.
		sig, err = rsa.SignPKCS1v15(rand.Reader, f.cert.key, crypto.SHA1, d[:])
	} else {
		d := sha256.Sum256(canonical)
		sig, err = rsa.SignPKCS1v15(rand.Reader, f.cert.key, crypto.SHA256, d[:])
	}
	require.NoError(t, err)
	if _, ok := m["Signature"]; !ok {
		m["Signature"] = base64.StdEncoding.EncodeToString(sig)
	}
	if _, ok := m["SigningCertURL"]; !ok {
		m["SigningCertURL"] = f.certURL()
	}
	b, err := json.Marshal(m)
	require.NoError(t, err)
	return b
}

func notification(version string) map[string]string {
	return map[string]string{
		"Type":             "Notification",
		"MessageId":        "22b80b92-fdea-4c2c-8f9d-bdfb0c7bf324",
		"TopicArn":         testTopic,
		"Message":          `{"eventType":"Delivery"}`,
		"Timestamp":        "2026-12-04T10:00:00.000Z",
		"SignatureVersion": version,
		"UnsubscribeURL":   "https://sns.eu-west-1.amazonaws.com/?Action=Unsubscribe",
	}
}

func TestSNSVerifyNotification(t *testing.T) {
	t.Parallel()
	f := newSNSFixture(t)
	for _, version := range []string{"1", "2"} {
		m, err := f.verifier.Verify(context.Background(), f.signed(t, notification(version)))
		require.NoError(t, err, "version %s", version)
		assert.Equal(t, "Notification", m.Type)
		assert.Equal(t, testTopic, m.TopicArn)
		assert.JSONEq(t, `{"eventType":"Delivery"}`, m.Message)
	}

	withSubject := notification("2")
	withSubject["Subject"] = "Amazon SES Email Event Notification"
	m, err := f.verifier.Verify(context.Background(), f.signed(t, withSubject))
	require.NoError(t, err)
	assert.Equal(t, "Amazon SES Email Event Notification", m.Subject)

	assert.Equal(t, int32(1), f.certFetch.Load(), "the certificate is cached by URL")
}

func TestSNSVerifyRefuses(t *testing.T) {
	t.Parallel()
	f := newSNSFixture(t)
	tamper := func(change func(m map[string]string)) []byte {
		m := notification("2")
		body := f.signed(t, m)
		var signed map[string]string
		require.NoError(t, json.Unmarshal(body, &signed))
		change(signed)
		b, err := json.Marshal(signed)
		require.NoError(t, err)
		return b
	}
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	for _, tc := range []struct {
		name string
		body []byte
	}{
		{"message changed", tamper(func(m map[string]string) { m["Message"] = `{"eventType":"Bounce"}` })},
		{"subject added", tamper(func(m map[string]string) { m["Subject"] = "x" })},
		{"signature from another key", tamper(func(m map[string]string) {
			d := sha256.Sum256(snsCanonical(&SNSMessage{Type: m["Type"], MessageID: m["MessageId"], TopicArn: m["TopicArn"], Message: m["Message"], Timestamp: m["Timestamp"]}))
			sig, err := rsa.SignPKCS1v15(rand.Reader, otherKey, crypto.SHA256, d[:])
			require.NoError(t, err)
			m["Signature"] = base64.StdEncoding.EncodeToString(sig)
		})},
		{"version 2 signature declared as 1", tamper(func(m map[string]string) { m["SignatureVersion"] = "1" })},
		{"unknown signature version", tamper(func(m map[string]string) { m["SignatureVersion"] = "3" })},
		{"signature not base64", tamper(func(m map[string]string) { m["Signature"] = "!!" })},
		{"topic not allowed", f.signed(t, func() map[string]string {
			m := notification("2")
			m["TopicArn"] = "arn:aws:sns:eu-west-1:000000000000:someone-else"
			return m
		}())},
		{"certificate host not allowed", f.signed(t, func() map[string]string {
			m := notification("2")
			m["SigningCertURL"] = "https://sns.eu-west-1.amazonaws.com.example.org/cert.pem"
			return m
		}())},
		{"certificate not found", f.signed(t, func() map[string]string {
			m := notification("2")
			m["SigningCertURL"] = f.srv.URL + "/missing.pem"
			return m
		}())},
		{"unknown type", tamper(func(m map[string]string) { m["Type"] = "Other" })},
		{"not json", []byte("Type=Notification")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, err := f.verifier.Verify(context.Background(), tc.body)
			require.Error(t, err)
			assert.Nil(t, m)
		})
	}
}

func TestSNSSubscriptionConfirmation(t *testing.T) {
	t.Parallel()
	f := newSNSFixture(t)
	body := f.signed(t, map[string]string{
		"Type":             "SubscriptionConfirmation",
		"MessageId":        "165545c9-2a5c-472c-8df2-7ff2be2b3b1b",
		"Token":            "tok",
		"TopicArn":         testTopic,
		"Message":          "You have chosen to subscribe to the topic.",
		"SubscribeURL":     f.srv.URL + "/subscribe?Action=ConfirmSubscription&Token=tok",
		"Timestamp":        "2026-12-04T10:00:00.000Z",
		"SignatureVersion": "1",
	})
	m, err := f.verifier.Verify(context.Background(), body)
	require.NoError(t, err)
	require.Equal(t, "SubscriptionConfirmation", m.Type)
	require.NoError(t, f.verifier.Confirm(context.Background(), m))
	assert.Equal(t, int32(1), f.subscribed.Load())

	t.Run("token is signed", func(t *testing.T) {
		var raw map[string]string
		require.NoError(t, json.Unmarshal(body, &raw))
		raw["Token"] = "other"
		changed, err := json.Marshal(raw)
		require.NoError(t, err)
		_, err = f.verifier.Verify(context.Background(), changed)
		require.Error(t, err)
	})
	t.Run("subscribe host not allowed", func(t *testing.T) {
		bad := *m
		bad.SubscribeURL = "https://attacker.example.org/subscribe"
		require.Error(t, f.verifier.Confirm(context.Background(), &bad))
	})
	t.Run("not a confirmation", func(t *testing.T) {
		n := *m
		n.Type = "Notification"
		require.Error(t, f.verifier.Confirm(context.Background(), &n))
		require.Error(t, f.verifier.Confirm(context.Background(), nil))
	})
	t.Run("refused by SNS", func(t *testing.T) {
		bad := *m
		bad.SubscribeURL = f.srv.URL + "/subscribe?Token=wrong"
		require.Error(t, f.verifier.Confirm(context.Background(), &bad))
	})
}

func TestSNSUnsubscribeConfirmation(t *testing.T) {
	t.Parallel()
	f := newSNSFixture(t)
	m, err := f.verifier.Verify(context.Background(), f.signed(t, map[string]string{
		"Type":             "UnsubscribeConfirmation",
		"MessageId":        "47138184-6831-46b8-8f7c-afc488602d7d",
		"Token":            "tok",
		"TopicArn":         testTopic,
		"Message":          "You have chosen to deactivate subscription.",
		"SubscribeURL":     f.srv.URL + "/subscribe?Token=tok",
		"Timestamp":        "2026-12-04T10:00:00.000Z",
		"SignatureVersion": "2",
	}))
	require.NoError(t, err)
	assert.Equal(t, "UnsubscribeConfirmation", m.Type)
}

func TestSNSProductionHostRule(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		url  string
		want bool
	}{
		{"https://sns.eu-west-1.amazonaws.com/SimpleNotificationService-abc.pem", true},
		{"https://sns.us-gov-west-1.amazonaws.com/x.pem", true},
		{"https://sns.cn-north-1.amazonaws.com.cn/x.pem", true},
		{"http://sns.eu-west-1.amazonaws.com/x.pem", false},
		{"https://sns.eu-west-1.amazonaws.com:8443/x.pem", false},
		{"https://user@sns.eu-west-1.amazonaws.com/x.pem", false},
		{"https://sns.eu-west-1.amazonaws.com.example.org/x.pem", false},
		{"https://evil-sns.eu-west-1.amazonaws.com/x.pem", false},
		{"https://sqs.eu-west-1.amazonaws.com/x.pem", false},
		{"https://sns.amazonaws.com/x.pem", false},
		{"https://example.org/sns.eu-west-1.amazonaws.com/x.pem", false},
		{"https://SNS.EU-WEST-1.AMAZONAWS.COM/x.pem", false},
	} {
		u, err := url.Parse(tc.url)
		require.NoError(t, err)
		assert.Equal(t, tc.want, snsHostAllowed(u), tc.url)
	}

	// The default verifier uses the production rule: a test server is refused
	// before anything is fetched.
	f := newSNSFixture(t)
	v := &SNSVerifier{AllowedTopics: []string{testTopic}, HTTP: f.srv.Client()}
	_, err := v.Verify(context.Background(), f.signed(t, notification("2")))
	require.Error(t, err)
	assert.Equal(t, int32(0), f.certFetch.Load())
}

func TestParseSESEvent(t *testing.T) {
	t.Parallel()
	mailPart := `"mail":{"timestamp":"2026-12-04T10:00:00.000Z","messageId":"ses-1","destination":["ann@example.org","bob@example.org"],"tags":{"fc_delivery_id":["mld_1"],"fc_message_id":["msg_1"]}}`
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339Nano, s)
		require.NoError(t, err)
		return v.UTC()
	}
	cb := func(recipient string, kind CallbackKind, permanent bool, when string) Callback {
		return Callback{Provider: "ses", DeliveryID: "mld_1", ProviderMessageID: "ses-1", Recipient: recipient, Kind: kind, Permanent: permanent, At: at(when)}
	}
	for _, tc := range []struct {
		name    string
		message string
		want    []Callback
		ignored bool
	}{
		{
			"delivery", `{"eventType":"Delivery",` + mailPart + `,"delivery":{"timestamp":"2026-12-04T10:00:02.500Z","recipients":["ann@example.org"]}}`,
			[]Callback{cb("ann@example.org", CallbackDelivered, false, "2026-12-04T10:00:02.500Z")},
			false,
		},
		{
			"permanent bounce", `{"eventType":"Bounce",` + mailPart + `,"bounce":{"bounceType":"Permanent","bounceSubType":"General","timestamp":"2026-12-04T10:00:03Z","bouncedRecipients":[{"emailAddress":"ann@example.org"},{"emailAddress":"bob@example.org"}]}}`,
			[]Callback{cb("ann@example.org", CallbackBounced, true, "2026-12-04T10:00:03Z"), cb("bob@example.org", CallbackBounced, true, "2026-12-04T10:00:03Z")},
			false,
		},
		{
			"transient bounce", `{"eventType":"Bounce",` + mailPart + `,"bounce":{"bounceType":"Transient","timestamp":"2026-12-04T10:00:03Z","bouncedRecipients":[{"emailAddress":"ann@example.org"}]}}`,
			[]Callback{cb("ann@example.org", CallbackBounced, false, "2026-12-04T10:00:03Z")},
			false,
		},
		{
			"complaint", `{"eventType":"Complaint",` + mailPart + `,"complaint":{"timestamp":"2026-12-04T11:00:00Z","complainedRecipients":[{"emailAddress":"bob@example.org"}]}}`,
			[]Callback{cb("bob@example.org", CallbackComplained, false, "2026-12-04T11:00:00Z")},
			false,
		},
		{
			"identity notification", `{"notificationType":"Complaint",` + mailPart + `,"complaint":{"timestamp":"2026-12-04T11:00:00Z","complainedRecipients":[{"emailAddress":"bob@example.org"}]}}`,
			[]Callback{cb("bob@example.org", CallbackComplained, false, "2026-12-04T11:00:00Z")},
			false,
		},
		{
			"reject", `{"eventType":"Reject",` + mailPart + `,"reject":{"reason":"Bad content"}}`,
			[]Callback{cb("ann@example.org", CallbackBounced, false, "2026-12-04T10:00:00Z"), cb("bob@example.org", CallbackBounced, false, "2026-12-04T10:00:00Z")},
			false,
		},
		{"send", `{"eventType":"Send",` + mailPart + `,"send":{}}`, nil, true},
		{"delivery delay", `{"eventType":"DeliveryDelay",` + mailPart + `}`, nil, true},
		{"open", `{"eventType":"Open",` + mailPart + `}`, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ignored, err := ParseSESEvent(tc.message)
			require.NoError(t, err)
			assert.Equal(t, tc.ignored, ignored)
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("no delivery tag", func(t *testing.T) {
		t.Parallel()
		got, _, err := ParseSESEvent(`{"eventType":"Delivery","mail":{"timestamp":"2026-12-04T10:00:00Z","messageId":"ses-2"},"delivery":{"recipients":["ann@example.org"]}}`)
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Empty(t, got[0].DeliveryID)
		assert.Equal(t, "ses-2", got[0].ProviderMessageID)
		assert.Equal(t, at("2026-12-04T10:00:00Z"), got[0].At, "the mail's timestamp when the event has none")
	})
	t.Run("malformed", func(t *testing.T) {
		t.Parallel()
		_, _, err := ParseSESEvent(`not json`)
		require.Error(t, err)
		_, _, err = ParseSESEvent(`{"eventType":"Delivery","mail":{"timestamp":"yesterday"},"delivery":{"recipients":["ann@example.org"]}}`)
		require.Error(t, err)
		_, _, err = ParseSESEvent(`{"eventType":"Delivery","mail":{},"delivery":{"recipients":["ann@example.org"]}}`)
		require.Error(t, err)
	})
}
