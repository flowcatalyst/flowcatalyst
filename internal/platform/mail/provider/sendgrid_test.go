package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testSendGridKey = "test-key"

// fakeSendGrid records requests and answers with handler.
type fakeSendGrid struct {
	mu       sync.Mutex
	requests []recordedRequest
}

type recordedRequest struct {
	Method, Path, Query, Auth string
	Body                      []byte
}

func newFakeSendGrid(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, body []byte)) (*fakeSendGrid, *SendGrid) {
	t.Helper()
	f := &fakeSendGrid{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.requests = append(f.requests, recordedRequest{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Auth: r.Header.Get("Authorization"), Body: body})
		f.mu.Unlock()
		handler(w, r, body)
	}))
	t.Cleanup(srv.Close)
	sg, err := NewSendGrid(SendGridConfig{BaseURL: srv.URL + "/", APIKey: testSendGridKey, HTTP: srv.Client()})
	require.NoError(t, err)
	return f, sg
}

func (f *fakeSendGrid) all() []recordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedRequest(nil), f.requests...)
}

func TestNewSendGridNeedsKey(t *testing.T) {
	t.Parallel()
	_, err := NewSendGrid(SendGridConfig{})
	require.Error(t, err)
	sg, err := NewSendGrid(SendGridConfig{APIKey: testSendGridKey})
	require.NoError(t, err)
	assert.Equal(t, "sendgrid", sg.Name())
	assert.Equal(t, sendGridDefaultBaseURL, sg.base)
}

func TestSendGridSend(t *testing.T) {
	t.Parallel()
	f, sg := newFakeSendGrid(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		w.Header().Set("X-Message-Id", "sg-abc")
		w.WriteHeader(http.StatusAccepted)
	})
	sent, err := sg.Send(context.Background(), testMessage())
	require.NoError(t, err)
	assert.Equal(t, "sg-abc", sent.ProviderMessageID)

	reqs := f.all()
	require.Len(t, reqs, 1)
	assert.Equal(t, http.MethodPost, reqs[0].Method)
	assert.Equal(t, "/v3/mail/send", reqs[0].Path)
	assert.Equal(t, "Bearer "+testSendGridKey, reqs[0].Auth)
	assert.JSONEq(t, `{
		"personalizations": [{
			"to": [{"email": "ann@example.org", "name": "Ann"}],
			"custom_args": {"fc_delivery_id": "mld_0ABC", "fc_message_id": "msg_0DEF"}
		}],
		"from": {"email": "orders@example.com", "name": "Orders"},
		"reply_to": {"email": "help@example.com"},
		"subject": "Your order",
		"content": [
			{"type": "text/plain", "value": "Hello Ann\nYour order is on its way."},
			{"type": "text/html", "value": "<p>Hello Ann</p>"}
		],
		"tracking_settings": {
			"click_tracking": {"enable": false, "enable_text": false},
			"open_tracking": {"enable": false}
		}
	}`, string(reqs[0].Body))
}

func TestSendGridSendHTMLOnlyNoReplyTo(t *testing.T) {
	t.Parallel()
	f, sg := newFakeSendGrid(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		w.WriteHeader(http.StatusAccepted)
	})
	m := testMessage()
	m.Text, m.ReplyTo, m.Recipient = "", "", "carol@example.org"
	_, err := sg.Send(context.Background(), m)
	require.NoError(t, err)
	var body map[string]any
	require.NoError(t, json.Unmarshal(f.all()[0].Body, &body))
	assert.NotContains(t, body, "reply_to")
	assert.Equal(t, []any{map[string]any{"type": "text/html", "value": "<p>Hello Ann</p>"}}, body["content"])
	to := body["personalizations"].([]any)[0].(map[string]any)["to"]
	assert.Equal(t, []any{map[string]any{"email": "carol@example.org"}}, to)
}

func TestSendGridSendErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		status int
		body   string
		kind   ErrorKind
		code   string
	}{
		{"unauthorized", 401, `{"errors":[{"message":"bad key"}]}`, Unusable, "SENDGRID_401"},
		{"forbidden", 403, ``, Unusable, "SENDGRID_403"},
		{"recipient refused", 400, `{"errors":[{"message":"Does not contain a valid address: ann@example.org","field":"personalizations.0.to.0.email"}]}`, Refused, "SENDGRID_400"},
		{"recipient list refused", 400, `{"errors":[{"message":"x","field":"personalizations.0.to"}]}`, Refused, "SENDGRID_400"},
		{"reply-to is not the recipient", 400, `{"errors":[{"message":"x","field":"reply_to.email"}]}`, Unusable, "SENDGRID_400"},
		{"other bad request", 400, `{"errors":[{"message":"x","field":"from.email"}]}`, Unusable, "SENDGRID_400"},
		{"bad request without json", 400, `nope`, Unusable, "SENDGRID_400"},
		{"payload too large", 413, ``, Unusable, "SENDGRID_413"},
		{"throttled", 429, ``, Transient, "SENDGRID_429"},
		{"server error", 500, ``, Transient, "SENDGRID_500"},
		{"unavailable", 503, ``, Transient, "SENDGRID_503"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, sg := newFakeSendGrid(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			_, err := sg.Send(context.Background(), testMessage())
			require.Error(t, err)
			var se *SendError
			require.ErrorAs(t, err, &se)
			assert.Equal(t, tc.kind, se.Kind)
			assert.Equal(t, tc.code, se.Code)
			assert.Equal(t, tc.kind, KindOf(err))
			assertNoPrivateText(t, err)
		})
	}
}

func TestSendGridSendTransportError(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	sg, err := NewSendGrid(SendGridConfig{BaseURL: url, APIKey: testSendGridKey})
	require.NoError(t, err)
	_, err = sg.Send(context.Background(), testMessage())
	require.Error(t, err)
	assert.Equal(t, Transient, KindOf(err))
	var se *SendError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "SENDGRID_TRANSPORT", se.Code)
	assertNoPrivateText(t, err)
}

// assertNoPrivateText checks an error carries no address, subject, body or key.
func assertNoPrivateText(t *testing.T, err error) {
	t.Helper()
	m := testMessage()
	for _, s := range []string{"@example", m.Subject, "Hello Ann", testSendGridKey} {
		assert.NotContains(t, err.Error(), s)
	}
}

const sgDomainJSON = `{
	"id": 42, "domain": "example.com", "valid": false,
	"dns": {
		"mail_cname": {"host": "em123.example.com", "type": "cname", "data": "u1.wl.sendgrid.net", "valid": false},
		"dkim1": {"host": "s1._domainkey.example.com", "type": "cname", "data": "s1.domainkey.u1.wl.sendgrid.net", "valid": false},
		"dkim2": {"host": "s2._domainkey.example.com", "type": "cname", "data": "s2.domainkey.u1.wl.sendgrid.net", "valid": false}
	}
}`

var sgDomainRecords = []DNSRecord{
	{Type: "CNAME", Name: "s1._domainkey.example.com", Value: "s1.domainkey.u1.wl.sendgrid.net", Purpose: "dkim", Provider: "sendgrid"},
	{Type: "CNAME", Name: "s2._domainkey.example.com", Value: "s2.domainkey.u1.wl.sendgrid.net", Purpose: "dkim", Provider: "sendgrid"},
	{Type: "CNAME", Name: "em123.example.com", Value: "u1.wl.sendgrid.net", Purpose: "return-path", Provider: "sendgrid"},
}

func TestSendGridRegisterDomain(t *testing.T) {
	t.Parallel()
	f, sg := newFakeSendGrid(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(sgDomainJSON))
	})
	records, err := sg.RegisterDomain(context.Background(), "example.com")
	require.NoError(t, err)
	assert.Equal(t, sgDomainRecords, records)
	reqs := f.all()
	require.Len(t, reqs, 1)
	assert.Equal(t, "/v3/whitelabel/domains", reqs[0].Path)
	assert.JSONEq(t, `{"domain":"example.com","automatic_security":true}`, string(reqs[0].Body))
}

func TestSendGridRegisterDomainExisting(t *testing.T) {
	t.Parallel()
	f, sg := newFakeSendGrid(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"errors":[{"message":"domain already exists","field":"domain"}]}`))
			return
		}
		_, _ = w.Write([]byte(`[{"id": 7, "domain": "other.example.com", "dns": {}}, ` + sgDomainJSON + `]`))
	})
	records, err := sg.RegisterDomain(context.Background(), "example.com")
	require.NoError(t, err)
	assert.Equal(t, sgDomainRecords, records)
	reqs := f.all()
	require.Len(t, reqs, 2)
	assert.Equal(t, http.MethodGet, reqs[1].Method)
	assert.Equal(t, "domain=example.com", reqs[1].Query)
}

func TestSendGridRegisterDomainFails(t *testing.T) {
	t.Parallel()
	_, sg := newFakeSendGrid(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`[]`))
	})
	_, err := sg.RegisterDomain(context.Background(), "example.com")
	require.Error(t, err)

	_, sg = newFakeSendGrid(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	_, err = sg.RegisterDomain(context.Background(), "example.com")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), testSendGridKey)
}

func TestSendGridDomainStatus(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		list  string
		valid bool
		want  DomainState
		calls int
	}{
		{"valid", `[` + sgDomainJSON + `]`, true, DomainVerified, 2},
		{"not yet valid", `[` + sgDomainJSON + `]`, false, DomainPending, 2},
		{"not registered", `[]`, false, DomainPending, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f, sg := newFakeSendGrid(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
				if r.Method == http.MethodGet {
					_, _ = w.Write([]byte(tc.list))
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"id": 42, "valid": tc.valid})
			})
			got, err := sg.DomainStatus(context.Background(), "example.com")
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
			reqs := f.all()
			require.Len(t, reqs, tc.calls)
			if tc.calls == 2 {
				assert.Equal(t, http.MethodPost, reqs[1].Method)
				assert.Equal(t, "/v3/whitelabel/domains/42/validate", reqs[1].Path)
			}
		})
	}
}
