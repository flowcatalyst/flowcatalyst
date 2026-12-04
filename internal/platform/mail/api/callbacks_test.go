package api

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail/provider"
)

type recorder struct{ got []provider.Callback }

func (r *recorder) ApplyCallback(_ context.Context, cb provider.Callback) (string, error) {
	r.got = append(r.got, cb)
	return "applied", nil
}

// The SendGrid route answers 404 unconfigured, 401 on a signature that does not verify (nothing
// applied), and applies the events of a signed body.
func TestSendGridCallbackRoute(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	pub, err := provider.ParseSendGridPublicKey(base64.StdEncoding.EncodeToString(der))
	require.NoError(t, err)

	rec := &recorder{}
	s := &State{}
	r := chi.NewRouter()
	MountCallbacks(r, s)
	body := `[{"event":"delivered","email":"zoe@example.com","timestamp":1700000000,"fc_delivery_id":"mld_1","sg_message_id":"abc.1"}]`
	post := func(ts, sig string) int {
		req := httptest.NewRequest(http.MethodPost, SendGridEventsPath, strings.NewReader(body))
		req.Header.Set("X-Twilio-Email-Event-Webhook-Timestamp", ts)
		req.Header.Set("X-Twilio-Email-Event-Webhook-Signature", sig)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}
	assert.Equal(t, http.StatusNotFound, post("1", "x"))

	s.SendGridWebhook = &provider.SendGridWebhook{PublicKey: pub}
	s.Callbacks = rec
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	assert.Equal(t, http.StatusUnauthorized, post(ts, "bm90IGEgc2lnbmF0dXJl"))
	assert.Empty(t, rec.got)

	sum := sha256.Sum256([]byte(ts + body))
	sig, err := ecdsa.SignASN1(rand.Reader, key, sum[:])
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, post(ts, base64.StdEncoding.EncodeToString(sig)))
	require.Len(t, rec.got, 1)
	assert.Equal(t, "sendgrid", rec.got[0].Provider)
	assert.Equal(t, provider.CallbackDelivered, rec.got[0].Kind)
}
