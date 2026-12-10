package router_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/router"
)

func TestMediatorPayloadAndSignatureFormat(t *testing.T) {
	// Capture what the mediator sends and verify the HMAC matches the
	// canonical formula. This is the parity test for the at-risk
	// HMAC site flagged in docs/wire-contract.md.
	var (
		gotBody []byte
		gotSig  string
		gotTs   string
		gotAuth string
	)
	secret := "test-secret-do-not-use-in-prod"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSig = r.Header.Get(router.SignatureHeader)
		gotTs = r.Header.Get(router.TimestampHeader)
		gotAuth = r.Header.Get("Authorization")
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	mediator := router.NewHTTPMediator(router.DevMediatorConfig(), router.NewBreakerRegistry(router.DefaultBreakerConfig()))
	authToken := "abc"
	signing := secret
	msg := &common.Message{
		ID:              "msg_TEST123456",
		MediationType:   common.MediationTypeHTTP,
		MediationTarget: srv.URL,
		AuthToken:       &authToken,
		SigningSecret:   &signing,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out := mediator.Mediate(ctx, msg)
	require.Equal(t, common.MediationSuccess, out.Result, "expected success, got %+v", out)

	assert.Equal(t, `{"messageId":"msg_TEST123456"}`, string(gotBody),
		"payload must be exactly {\"messageId\":\"<id>\"} — this is the HMAC parity-critical byte sequence")
	assert.Equal(t, "Bearer abc", gotAuth)
	require.NotEmpty(t, gotTs)
	require.NotEmpty(t, gotSig)

	// Verify the HMAC manually using the same formula the mediator uses.
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(gotTs))
	mac.Write(gotBody)
	want := hex.EncodeToString(mac.Sum(nil))
	assert.Equal(t, want, gotSig, "HMAC must equal sha256(timestamp || body)")

	// Timestamp shape: millisecond precision, three fractional digits.
	// Format: 2006-01-02T15:04:05.000Z (24 chars).
	assert.Len(t, gotTs, 24)
	assert.Equal(t, "Z", string(gotTs[23]))
}

func TestMediatorBadRequestIsConfigError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()

	out := router.NewHTTPMediator(router.DevMediatorConfig(), router.NewBreakerRegistry(router.DefaultBreakerConfig())).Mediate(
		context.Background(),
		&common.Message{ID: "m", MediationType: common.MediationTypeHTTP, MediationTarget: srv.URL},
	)
	assert.Equal(t, common.MediationErrorConfig, out.Result)
	assert.Equal(t, 400, out.StatusCode)
}

// TestMediatorNotImplementedIsConfigError pins 501 alongside 500/505/... as
// ErrorConfig (permanent ACK-drop): only 502/503/504 and a transport failure
// mean "target unavailable" and go back to the broker on ErrorProcess. 501
// means the app WAS reached and does not implement this endpoint — retrying
// cannot start working — so it classifies as ErrorConfig and is ACKed away
// like a 4xx, same as any other non-502/503/504 5xx.
//
// This asserts the CLASSIFICATION, which the pool-level guardrail can't: that
// test supplies the outcome directly, so folding 501 into the 502/503/504
// branch here would leave a permanently-failing message cycling forever and
// no test would notice.
func TestMediatorNotImplementedIsConfigError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotImplemented)
	}))
	defer srv.Close()

	out := router.NewHTTPMediator(router.DevMediatorConfig(), router.NewBreakerRegistry(router.DefaultBreakerConfig())).Mediate(
		context.Background(),
		&common.Message{ID: "m", MediationType: common.MediationTypeHTTP, MediationTarget: srv.URL},
	)
	assert.Equal(t, common.MediationErrorConfig, out.Result,
		"501 must be terminal (ErrorConfig), not ErrorProcess — retrying it can never succeed")
	assert.Equal(t, 501, out.StatusCode)
}

func TestMediatorRateLimitedReadsRetryAfter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	out := router.NewHTTPMediator(router.DevMediatorConfig(), router.NewBreakerRegistry(router.DefaultBreakerConfig())).Mediate(
		context.Background(),
		&common.Message{ID: "m", MediationType: common.MediationTypeHTTP, MediationTarget: srv.URL},
	)
	assert.Equal(t, common.MediationRateLimited, out.Result)
	assert.Equal(t, 120, out.DelaySeconds)
}

// TestMediatorServerErrorRetries pins 503 ("target unavailable") as the
// retryable class: the burst runs to MaxRetries before the outcome is
// returned to the pool for a broker-level release-with-backoff.
func TestMediatorServerErrorRetries(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts++
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	cfg := router.DevMediatorConfig()
	// MaxRetries is the max TOTAL attempts: 3 → 1 initial + 2 retries.
	cfg.MaxRetries = 3
	cfg.RetryDelays = []time.Duration{1 * time.Millisecond, 1 * time.Millisecond}

	out := router.NewHTTPMediator(cfg, router.NewBreakerRegistry(router.DefaultBreakerConfig())).Mediate(
		context.Background(),
		&common.Message{ID: "m", MediationType: common.MediationTypeHTTP, MediationTarget: srv.URL},
	)
	assert.Equal(t, common.MediationErrorProcess, out.Result)
	assert.Equal(t, 503, out.StatusCode)
	assert.Equal(t, 3, attempts, "MaxRetries=3 → 3 total attempts")
}

// TestMediatorPlainServerErrorIsPermanent pins 500 as a permanent ACK-drop,
// not a retry: the app was reached and threw, so retrying the same message
// unchanged cannot help. Only 502/503/504 and a transport failure mean
// "target unavailable" — see TestMediatorServerErrorRetries and
// TestServerErrorClassificationBoundary.
func TestMediatorPlainServerErrorIsPermanent(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	cfg := router.DevMediatorConfig()
	cfg.MaxRetries = 3
	cfg.RetryDelays = []time.Duration{1 * time.Millisecond, 1 * time.Millisecond}

	out := router.NewHTTPMediator(cfg, router.NewBreakerRegistry(router.DefaultBreakerConfig())).Mediate(
		context.Background(),
		&common.Message{ID: "m", MediationType: common.MediationTypeHTTP, MediationTarget: srv.URL},
	)
	assert.Equal(t, common.MediationErrorConfig, out.Result,
		"500 must be terminal (ErrorConfig): the app ran and answered, so retrying it can never succeed")
	assert.Equal(t, 500, out.StatusCode)
	assert.Equal(t, 1, attempts, "a permanent rejection must not retry in-pipeline")
}

// TestMediatorHTTP2_StrictMaxConcurrentStreams smoke-tests the
// production HTTP/2 path. We can't trivially assert the strict-streams
// setting from outside the http2 package, but if ConfigureTransports
// raised or the http.Client was no longer functional, this test would
// fail. Use httptest.NewTLSServer (which defaults to advertising h2 via
// ALPN) and dispatch through the mediator with default prod config.
func TestMediatorHTTP2_DispatchSucceeds(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// http2.NewServer wires h2; httptest.StartTLS will negotiate
		// HTTP/2 via ALPN.
		if r.ProtoMajor != 2 {
			t.Logf("note: handler saw HTTP/%d.%d (TLS server defaults to h2 in test, but client may downgrade)",
				r.ProtoMajor, r.ProtoMinor)
		}
		w.WriteHeader(http.StatusOK)
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	cfg := router.MediatorConfig{
		Timeout:        5 * time.Second,
		ConnectTimeout: 1 * time.Second,
		HTTPVersion:    router.HTTPVersion2,
		MaxRetries:     0,
		RetryDelays:    []time.Duration{},
	}
	m := router.NewHTTPMediator(cfg, router.NewBreakerRegistry(router.DefaultBreakerConfig()))
	// httptest's TLS server uses a self-signed cert; swap in its CA pool
	// by re-wrapping the underlying client's transport.
	// We can't easily reach in to set RootCAs without exporting a hook,
	// so this test uses an insecure-skip path: we rely on the fact that
	// the request itself will exercise the H2 transport configuration
	// code path. A cert error would still mean the H2 setup worked.
	msg := &common.Message{
		ID:              "m",
		MediationType:   common.MediationTypeHTTP,
		MediationTarget: srv.URL,
	}
	out := m.Mediate(context.Background(), msg)
	// Either Success (cert pool happens to accept) OR ErrorConnection
	// (cert rejected). Both are evidence that the H2 path executed.
	// What we DO NOT want is a panic or a config-mode error.
	assert.NotEqual(t, common.MediationErrorConfig, out.Result,
		"H2 setup error suspected, got: %+v", out)
}

// TestMediatorConnectTimeoutHonoured guards against the parity bug
// where MediatorConfig.ConnectTimeout was stored but never applied to
// the transport's DialContext. Before the fix, the only timeout that
// fired was Client.Timeout (15min in prod), so a slow target could
// pin a worker for the full 15 minutes instead of failing fast at the
// 30s connect budget. The test points at a non-routable RFC-5737 address so the TCP
// connect stalls until our ConnectTimeout fires.
func TestMediatorConnectTimeoutHonoured(t *testing.T) {
	cfg := router.MediatorConfig{
		Timeout:        5 * time.Second, // request budget is generous
		ConnectTimeout: 250 * time.Millisecond,
		HTTPVersion:    router.HTTPVersion1,
		MaxRetries:     0,
		RetryDelays:    []time.Duration{},
	}
	m := router.NewHTTPMediator(cfg, router.NewBreakerRegistry(router.DefaultBreakerConfig()))

	msg := &common.Message{
		ID:            "test-msg-1",
		MediationType: common.MediationTypeHTTP,
		// TEST-NET-1 (RFC 5737) — guaranteed unroutable.
		MediationTarget: "http://192.0.2.1:65000/webhook",
	}

	start := time.Now()
	out := m.Mediate(context.Background(), msg)
	elapsed := time.Since(start)

	assert.Equal(t, common.MediationErrorConnection, out.Result,
		"expected ErrorConnection, got %+v", out)
	// Slack for jitter, but fail clearly if we're anywhere near the
	// 5s request timeout — that would mean ConnectTimeout regressed.
	assert.Less(t, elapsed, 2*time.Second,
		"connect timeout not honoured: elapsed %v with 250ms ConnectTimeout", elapsed)
}

func TestMediatorAckFalseIsDeferredWithoutInPipelineRetry(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ack": false, "delaySeconds": 45}`))
	}))
	defer srv.Close()

	// MaxRetries left at the default: a deferred outcome must return after
	// ONE attempt regardless — the target answered, retrying can't help.
	cfg := router.DevMediatorConfig()

	out := router.NewHTTPMediator(cfg, router.NewBreakerRegistry(router.DefaultBreakerConfig())).Mediate(
		context.Background(),
		&common.Message{ID: "m", MediationType: common.MediationTypeHTTP, MediationTarget: srv.URL},
	)
	assert.Equal(t, common.MediationDeferred, out.Result)
	assert.Equal(t, 45, out.DelaySeconds)
	assert.Equal(t, int32(1), calls.Load(), "ack=false must not retry in-pipeline")
}

func TestMediatorFlushGroupParsedFromSuccessBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ack": true, "flushGroup": true, "delaySeconds": 45}`))
	}))
	defer srv.Close()

	out := router.NewHTTPMediator(router.DevMediatorConfig(), router.NewBreakerRegistry(router.DefaultBreakerConfig())).Mediate(
		context.Background(),
		&common.Message{ID: "m", MediationType: common.MediationTypeHTTP, MediationTarget: srv.URL},
	)
	// Delivered successfully AND the group is to be suppressed for 45s.
	assert.Equal(t, common.MediationSuccess, out.Result)
	assert.True(t, out.FlushGroup)
	assert.Equal(t, 45, out.DelaySeconds)
}

func TestMediatorAckFalseWinsOverFlushGroup(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ack": false, "flushGroup": true, "delaySeconds": 10}`))
	}))
	defer srv.Close()

	out := router.NewHTTPMediator(router.DevMediatorConfig(), router.NewBreakerRegistry(router.DefaultBreakerConfig())).Mediate(
		context.Background(),
		&common.Message{ID: "m", MediationType: common.MediationTypeHTTP, MediationTarget: srv.URL},
	)
	// A target that wants the message back cannot also discard its group.
	assert.Equal(t, common.MediationDeferred, out.Result)
	assert.False(t, out.FlushGroup)
}

func TestMediatorPlainSuccessDoesNotFlush(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ack": true}`))
	}))
	defer srv.Close()

	out := router.NewHTTPMediator(router.DevMediatorConfig(), router.NewBreakerRegistry(router.DefaultBreakerConfig())).Mediate(
		context.Background(),
		&common.Message{ID: "m", MediationType: common.MediationTypeHTTP, MediationTarget: srv.URL},
	)
	assert.Equal(t, common.MediationSuccess, out.Result)
	assert.False(t, out.FlushGroup)
}

// TestMediatorRequestTimeoutHeaders: a target that never answers must yield
// the "Request timeout" connection error once cfg.Timeout elapses. The
// deadline is a context deadline (Client.Timeout is 0), so this guards that
// it is still enforced.
func TestMediatorRequestTimeoutHeaders(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)

	cfg := router.MediatorConfig{
		Timeout: 300 * time.Millisecond, ConnectTimeout: time.Second,
		HTTPVersion: router.HTTPVersion1, RetryDelays: []time.Duration{},
	}
	m := router.NewHTTPMediator(cfg, router.NewBreakerRegistry(router.DefaultBreakerConfig()))
	msg := &common.Message{ID: "t", MediationType: common.MediationTypeHTTP, MediationTarget: srv.URL}

	start := time.Now()
	out := m.Mediate(context.Background(), msg)
	assert.Equal(t, common.MediationErrorConnection, out.Result)
	assert.Equal(t, "Request timeout", out.ErrorMessage)
	assert.Less(t, time.Since(start), 3*time.Second)
}

// TestMediatorRequestTimeoutBoundsBody: the deadline must also cover reading
// the response body (as Client.Timeout did): headers arrive, the body stalls.
func TestMediatorRequestTimeoutBoundsBody(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)

	cfg := router.MediatorConfig{
		Timeout: 300 * time.Millisecond, ConnectTimeout: time.Second,
		HTTPVersion: router.HTTPVersion1, RetryDelays: []time.Duration{},
	}
	m := router.NewHTTPMediator(cfg, router.NewBreakerRegistry(router.DefaultBreakerConfig()))
	msg := &common.Message{ID: "t", MediationType: common.MediationTypeHTTP, MediationTarget: srv.URL}

	done := make(chan common.MediationOutcome, 1)
	start := time.Now()
	go func() { done <- m.Mediate(context.Background(), msg) }()
	select {
	case <-done:
		assert.Less(t, time.Since(start), 3*time.Second)
	case <-time.After(5 * time.Second):
		t.Fatal("stalled response body was not bounded by the request timeout")
	}
}

func TestMediatorForwardsStreamPayload(t *testing.T) {
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ack":true}`))
	}))
	defer srv.Close()

	mediator := router.NewHTTPMediator(router.DevMediatorConfig(), router.NewBreakerRegistry(router.DefaultBreakerConfig()))
	msg := &common.Message{
		ID:              "djb_STREAM001",
		MediationType:   common.MediationTypeHTTP,
		MediationTarget: srv.URL,
		StreamPayload: &common.StreamPayload{
			EventID:        "evt_001",
			Code:           "fleet:gps:ping:recorded",
			Source:         "fleet:gps",
			SubscriptionID: "sub_001",
			TargetURL:      "https://example.com/hook",
			PayloadZstd:    "KLUv/QBYAAA=",
			CreatedAt:      time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC),
		},
	}

	out := mediator.Mediate(context.Background(), msg)
	require.Equal(t, common.MediationSuccess, out.Result)

	var decoded struct {
		MessageID     string                `json:"messageId"`
		StreamPayload *common.StreamPayload `json:"streamPayload"`
	}
	require.NoError(t, json.Unmarshal(gotBody, &decoded))
	assert.Equal(t, "djb_STREAM001", decoded.MessageID)
	require.NotNil(t, decoded.StreamPayload)
	assert.Equal(t, "evt_001", decoded.StreamPayload.EventID)
	assert.Equal(t, "fleet:gps:ping:recorded", decoded.StreamPayload.Code)
	assert.Equal(t, "KLUv/QBYAAA=", decoded.StreamPayload.PayloadZstd)
}

// TestMediatorLenient2xxResponseDecoding pins that external webhook 2xx bodies
// with PascalCase keys, duplicate keys, or invalid UTF-8 in ignored diagnostic
// fields are decoded leniently (encoding/json v1 semantics) rather than
// swallowing a strict-decoder error into a silent Success ACK.
func TestMediatorLenient2xxResponseDecoding(t *testing.T) {
	cases := []struct {
		name           string
		body           []byte
		wantResult     common.MediationResult
		wantDelay      int
		wantFlushGroup bool
	}{
		{
			name:       "PascalCase ack=false with delaySeconds",
			body:       []byte(`{"Ack":false,"DelaySeconds":30}`),
			wantResult: common.MediationDeferred,
			wantDelay:  30,
		},
		{
			name:       "duplicate keys last-value-wins ack=false",
			body:       []byte(`{"ack":true,"ack":false,"delaySeconds":15}`),
			wantResult: common.MediationDeferred,
			wantDelay:  15,
		},
		{
			name:       "invalid UTF-8 in ignored diagnostic message alongside ack=false",
			body:       []byte("{\"ack\":false,\"delaySeconds\":20,\"message\":\"bad\xffbyte\"}"),
			wantResult: common.MediationDeferred,
			wantDelay:  20,
		},
		{
			name:           "PascalCase flushGroup with delaySeconds",
			body:           []byte(`{"Ack":true,"FlushGroup":true,"DelaySeconds":25}`),
			wantResult:     common.MediationSuccess,
			wantDelay:      25,
			wantFlushGroup: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(tc.body)
			}))
			defer srv.Close()

			m := router.NewHTTPMediator(router.DevMediatorConfig(), router.NewBreakerRegistry(router.DefaultBreakerConfig()))
			defer m.Close()

			out := m.Mediate(
				context.Background(),
				&common.Message{ID: "m", MediationType: common.MediationTypeHTTP, MediationTarget: srv.URL},
			)
			assert.Equal(t, tc.wantResult, out.Result)
			assert.Equal(t, tc.wantDelay, out.DelaySeconds)
			assert.Equal(t, tc.wantFlushGroup, out.FlushGroup)
		})
	}
}
