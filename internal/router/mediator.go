// Package router is the FlowCatalyst message router (fc-router). It consumes messages
// from per-pool queue consumers, applies rate limits and circuit
// breakers, and delivers via HTTP webhook (with HMAC-SHA256 signing).
package router

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/http2"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
)

// SignatureHeader carries the webhook HMAC signature.
const SignatureHeader = "X-FLOWCATALYST-SIGNATURE"

// TimestampHeader carries the webhook signing timestamp.
const TimestampHeader = "X-FLOWCATALYST-TIMESTAMP"

// Mediator delivers a message to its target. The HTTP implementation
// signs the payload with HMAC-SHA256 when a signing secret is supplied.
type Mediator interface {
	Mediate(ctx context.Context, m *common.Message) common.MediationOutcome
}

// HTTPVersion controls the negotiated HTTP version.
type HTTPVersion int

const (
	HTTPVersion1 HTTPVersion = iota // HTTP/1.1
	HTTPVersion2                    // HTTP/2 via ALPN
)

// MediatorConfig configures the HTTP mediator.
type MediatorConfig struct {
	Timeout             time.Duration
	ConnectTimeout      time.Duration
	TLSHandshakeTimeout time.Duration
	HTTPVersion         HTTPVersion
	MaxRetries          int
	RetryDelays         []time.Duration
	// HostPoolSizing tunes the per-host HTTP/2 connection pool (slot
	// grow/shrink).
	// Zero-value Sizing means "use the default for the negotiated HTTP
	// version" — DefaultHostPoolSizing for HTTP/2, HTTP1HostPoolSizing
	// for HTTP/1.1.
	HostPoolSizing HostPoolSizing
	// HTTP2ReadIdleTimeout and HTTP2PingTimeout are the HTTP/2 connection
	// health check: once a connection has received no frame for
	// HTTP2ReadIdleTimeout the client sends a PING, and if no PING ack arrives
	// within HTTP2PingTimeout it closes the connection, failing every request
	// on it with a retryable connection error.
	//
	// Without it a half-open connection (a NAT or load-balancer idle drop, a
	// peer that vanished without a FIN or RST) is noticed only when each
	// request's own deadline expires — Timeout, 15 minutes by contract — and
	// all of that host's deliveries share a handful of connections, so they
	// all stall together, holding their pool slots. The PING is answered by
	// the peer's HTTP/2 layer, not its handler, so a healthy connection
	// carrying a legitimately long request is never closed by it. Zero
	// disables the health check (the x/net default).
	HTTP2ReadIdleTimeout time.Duration
	HTTP2PingTimeout     time.Duration
}

// Defaults for the HTTP/2 connection health check (MediatorConfig). 30 s of
// read silence is long enough that a busy connection never pings (any
// response frame resets it) and an idle one costs one 8-byte PING per 30 s;
// 15 s for the ack is several orders of magnitude above any real round trip.
// A dead connection is therefore found and closed within ~45 s instead of
// ~15 minutes.
const (
	defaultHTTP2ReadIdleTimeout = 30 * time.Second
	defaultHTTP2PingTimeout     = 15 * time.Second
)

// DefaultMediatorConfig returns the production defaults (15min timeout, HTTP/2).
func DefaultMediatorConfig() MediatorConfig {
	return MediatorConfig{
		Timeout:             15 * time.Minute,
		ConnectTimeout:      30 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
		HTTPVersion:         HTTPVersion2,
		MaxRetries:          3,
		RetryDelays:         []time.Duration{1 * time.Second, 2 * time.Second, 3 * time.Second},
		HostPoolSizing:      DefaultHostPoolSizing(),

		HTTP2ReadIdleTimeout: defaultHTTP2ReadIdleTimeout,
		HTTP2PingTimeout:     defaultHTTP2PingTimeout,
	}
}

// DevMediatorConfig is the developer-friendly variant (30s timeout, HTTP/1.1).
func DevMediatorConfig() MediatorConfig {
	c := DefaultMediatorConfig()
	c.Timeout = 30 * time.Second
	c.ConnectTimeout = 10 * time.Second
	c.HTTPVersion = HTTPVersion1
	c.HostPoolSizing = HTTP1HostPoolSizing()
	return c
}

// HTTPMediator delivers via net/http with a per-host HTTP/2 connection
// pool (HostPoolRegistry). Each origin gets one or more *http.Client
// slots, each backed by its own *http.Transport so the slots' h2
// connection pools are independent.
type HTTPMediator struct {
	pools    *HostPoolRegistry
	cfg      MediatorConfig
	breakers *BreakerRegistry
	warnings *WarningService // optional; set via SetWarnings. nil → no-op.

	// protoCounts tallies the negotiated protocol (resp.Proto, e.g.
	// "HTTP/2.0" or "HTTP/1.1") of every response actually received, one
	// atomic counter per distinct value. There is no pre-existing
	// HTTP-version metric in the Prometheus collector (routerCollector
	// reads pool/queue/breaker snapshots, not the mediator), so this is a
	// self-contained counter exposed via ProtoCounts for tests and future
	// wiring, rather than a new label threaded through that collector.
	protoCounts sync.Map // string -> *atomic.Uint64
}

// recordProto increments the counter for proto (resp.Proto). Called for
// every response actually received, regardless of status code — the
// count answers "what protocol did deliveries negotiate", not "how many
// succeeded".
func (m *HTTPMediator) recordProto(proto string) {
	v, _ := m.protoCounts.LoadOrStore(proto, new(atomic.Uint64))
	v.(*atomic.Uint64).Add(1)
}

// ProtoCounts returns a snapshot of negotiated-protocol counts, e.g.
// {"HTTP/2.0": 41, "HTTP/1.1": 2}.
func (m *HTTPMediator) ProtoCounts() map[string]uint64 {
	out := make(map[string]uint64)
	m.protoCounts.Range(func(k, v any) bool {
		out[k.(string)] = v.(*atomic.Uint64).Load()
		return true
	})
	return out
}

// NewHTTPMediator wires an HTTP mediator with the supplied config.
// Each per-slot *http.Client has its own Transport, tuned as:
//
//   - MaxIdleConnsPerHost = 10
//   - IdleConnTimeout = 90s
//   - DialContext.Timeout = ConnectTimeout
//   - request deadline = Timeout (context deadline in mediateOnce)
//
// HTTP/2 specifics:
//   - http2.Transport.StrictMaxConcurrentStreams=false: when a server's
//     advertised stream limit is reached the client opens another
//     connection rather than queueing inside one. (true queued the excess
//     and, once in-flight per connection passed the limit, never served
//     it — every delivery hung.)
//   - Per-host pool grows additional slots (each a separate h2
//     connection) when in-flight on every slot exceeds the high
//     watermark, raising the effective concurrent-stream cap.
//
// `ResponseHeaderTimeout` is intentionally NOT set: it would shadow
// the request deadline for the response-header phase only and obscure which
// timeout is actually enforced. Single source of truth: cfg.Timeout.
func NewHTTPMediator(cfg MediatorConfig, breakers *BreakerRegistry) *HTTPMediator {
	sizing := cfg.HostPoolSizing
	if sizing.MaxSlotsPerHost == 0 {
		if cfg.HTTPVersion == HTTPVersion1 {
			sizing = HTTP1HostPoolSizing()
		} else {
			sizing = DefaultHostPoolSizing()
		}
		cfg.HostPoolSizing = sizing
	}
	builder := newClientBuilder(cfg)
	pools := NewHostPoolRegistry(sizing, builder)
	pools.StartSweep()
	return &HTTPMediator{pools: pools, cfg: cfg, breakers: breakers}
}

// Close stops the host-pool sweep goroutine. Safe to call multiple
// times. Calls to Mediate after Close are still permitted but the pool
// will no longer shrink in the background.
func (m *HTTPMediator) Close() {
	if m.pools != nil {
		m.pools.Close()
	}
}

// HostPools is exposed for tests/metrics. Production code should not
// poke at the registry directly.
func (m *HTTPMediator) HostPools() *HostPoolRegistry { return m.pools }

// SetWarnings wires a WarningService so configuration-class responses surface on
// /warnings and degrade health. Opt-in: when unset, warnConfig only logs. Set
// once at startup, before serving.
func (m *HTTPMediator) SetWarnings(ws *WarningService) { m.warnings = ws }

// warnConfig logs a configuration-class warning and, when a WarningService is
// wired, records it so it shows on /warnings and (for Critical, e.g. 501)
// degrades health.
func (m *HTTPMediator) warnConfig(ctx context.Context, severity WarningSeverity, message string, msg *common.Message) {
	mediationLogger(ctx, msg).Warn("mediation config error", "target", msg.MediationTarget,
		"detail", message, "severity", severity)
	if m.warnings != nil {
		m.warnings.Add(WarningCategoryConfiguration, severity, message, "HttpMediator")
	}
}

// schemeRoundTripper dispatches an outbound request to one of two
// transports by URL scheme. Go's stdlib http.Transport never negotiates
// HTTP/2 over cleartext — http2.ConfigureTransports only wires ALPN
// negotiation into the TLS handshake — so an "http://" target under a
// ForceAttemptHTTP2 transport silently runs HTTP/1.1 forever. h2c
// (cleartext h2, prior-knowledge) needs its own http2.Transport with
// AllowHTTP set and a DialTLSContext that hands back a plain net.Conn.
// Splitting by scheme keeps https on the ALPN-negotiated path (h2, or h1
// for a peer that doesn't advertise h2) and routes http to the h2c path,
// with no silent downgrade either way: an h2c target that turns out to
// speak HTTP/1.1 only fails the request (protocol-preface mismatch)
// rather than falling back.
type schemeRoundTripper struct {
	h2c   http.RoundTripper // AllowHTTP h2c transport, scheme "http"
	other http.RoundTripper // ALPN-negotiated transport, everything else
}

func (t *schemeRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL != nil && req.URL.Scheme == "http" && t.h2c != nil {
		return t.h2c.RoundTrip(req)
	}
	return t.other.RoundTrip(req)
}

// newClientBuilder returns a ClientBuilder that mints a fresh
// *http.Client with its own *http.Transport per call. Each Transport
// owns its own connection pool, so two slots backed by separate
// Transports give us two independent h2 connections to the origin.
func newClientBuilder(cfg MediatorConfig) ClientBuilder {
	return func() *http.Client {
		dialer := &net.Dialer{
			Timeout:   cfg.ConnectTimeout,
			KeepAlive: 30 * time.Second,
		}
		// No delivery policy here (owner decision #56, 2026-10-01): router
		// targets are first-party (queue config, our own apps' pointers). The
		// endpoint that receives a pointer checks its own target when it
		// delivers, and subscriptions and jobs are validated when written.
		transport := &http.Transport{
			DialContext:         dialer.DialContext,
			MaxIdleConnsPerHost: 10,
			IdleConnTimeout:     90 * time.Second,
			TLSHandshakeTimeout: cfg.TLSHandshakeTimeout,
		}
		var roundTripper http.RoundTripper = transport
		if cfg.HTTPVersion == HTTPVersion1 {
			transport.ForceAttemptHTTP2 = false
			transport.TLSNextProto = map[string]func(authority string, c *tls.Conn) http.RoundTripper{}
		} else {
			transport.ForceAttemptHTTP2 = true
			// StrictMaxConcurrentStreams stays false (the default). With it set,
			// the server's advertised SETTINGS_MAX_CONCURRENT_STREAMS becomes a
			// cap on TOTAL streams: the client queues the excess inside the
			// transport rather than opening another connection, and once the
			// requests in flight per connection pass that limit the queued ones
			// are never served — every delivery hangs. Left false, the client
			// opens extra connections as needed to keep each one under the
			// server's limit, which is what a stream limit asks for. See
			// TestMediatorDoesNotWedgeWhenInFlightExceedsServerStreamLimit.
			//nolint:staticcheck // SA1019: x/net http2 is deprecated for http.Transport.HTTP2; migration deferred, it changes stream-limit behaviour (see comment above).
			if h2, err := http2.ConfigureTransports(transport); err == nil && h2 != nil {
				h2.StrictMaxConcurrentStreams = false
				h2.ReadIdleTimeout = cfg.HTTP2ReadIdleTimeout
				h2.PingTimeout = cfg.HTTP2PingTimeout
			}
			// h2c (cleartext, prior-knowledge): the transport above only
			// ever negotiates h2 via TLS ALPN, so a plain "http://" target
			// needs its own transport that skips negotiation entirely and
			// speaks the HTTP/2 preface straight over a raw TCP conn.
			//nolint:staticcheck // SA1019: as above; h2c prior-knowledge needs the http2.Transport until http.Transport.Protocols covers it.
			h2cTransport := &http2.Transport{
				AllowHTTP:                  true,
				StrictMaxConcurrentStreams: false, // see the TLS transport above
				ReadIdleTimeout:            cfg.HTTP2ReadIdleTimeout,
				PingTimeout:                cfg.HTTP2PingTimeout,
				DialTLSContext: func(ctx context.Context, network, addr string, _ *tls.Config) (net.Conn, error) {
					return dialer.DialContext(ctx, network, addr)
				},
			}
			roundTripper = &schemeRoundTripper{h2c: h2cTransport, other: transport}
		}
		return &http.Client{
			Transport: roundTripper,
			// Timeout is deliberately 0: schemeRoundTripper is not a transport
			// net/http recognises, so a non-zero Client.Timeout takes its slow
			// path (an extra goroutine, timer, context and channels per
			// request). mediateOnce enforces cfg.Timeout with a context
			// deadline that also spans the response body read.
			// Never follow a redirect. Go's default follows up to ten, and for
			// 301/302/303 it rewrites the POST to a GET and drops the body — so
			// the redirect target would receive an empty GET, answer 2xx, and
			// the router would record a delivery that never carried the
			// message. 307/308 preserve the body but still deliver it to a URL
			// nobody configured.
			//
			// ErrUseLastResponse hands the 3xx back as the final response,
			// where mediateOnce classifies it as a permanent configuration
			// error: the target is telling us its address is wrong, and only
			// someone changing the subscription can fix that.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
}

// mediationPayload is the JSON body sent to the target.
type mediationPayload struct {
	MessageID string `json:"messageId"`
}

// marshalMediationPayload returns json.Marshal(mediationPayload{MessageID: id})
// byte for byte. Message ids are TSIDs / UUID-like, so the common case is
// built directly (one exactly-sized buffer, no boxing of the struct, no
// encoder state); an id with anything json.Marshal would escape (quotes,
// backslash, control characters, <, >, &, non-ASCII) takes the encoder.
func marshalMediationPayload(id string) ([]byte, error) {
	for i := 0; i < len(id); i++ {
		c := id[i]
		if c < 0x20 || c > 0x7e || c == '"' || c == '\\' || c == '<' || c == '>' || c == '&' {
			return json.Marshal(mediationPayload{MessageID: id})
		}
	}
	const prefix, suffix = `{"messageId":"`, `"}`
	b := make([]byte, 0, len(prefix)+len(id)+len(suffix))
	b = append(b, prefix...)
	b = append(b, id...)
	return append(b, suffix...), nil
}

// streamMediationPayload is the JSON body sent to /api/dispatch/stream-process
// when a queue message carries a self-contained StreamPayload.
type streamMediationPayload struct {
	MessageID     string                `json:"messageId"`
	StreamPayload *common.StreamPayload `json:"streamPayload"`
}

// marshalMediationBody builds the HTTP mediation body for msg: byte-identical
// {"messageId":"<id>"} for durable messages, and {"messageId":"<id>",
// "streamPayload":{...}} when msg.StreamPayload is present.
func marshalMediationBody(msg *common.Message) ([]byte, error) {
	if msg.StreamPayload == nil {
		return marshalMediationPayload(msg.ID)
	}
	return json.Marshal(streamMediationPayload{
		MessageID:     msg.ID,
		StreamPayload: msg.StreamPayload,
	})
}

// mediationResponse is what we expect back from the target.
type mediationResponse struct {
	Ack          *bool   `json:"ack,omitempty"`
	DelaySeconds *uint32 `json:"delaySeconds,omitempty"`
	// NotBefore (RFC 3339) is, with ack=false, WHEN the target wants the
	// message back: redelivered no earlier than this instant. It takes
	// precedence over delaySeconds, which a target may send beside it for a
	// router that predates it. Unparseable = absent.
	NotBefore *string `json:"notBefore,omitempty"`
	// FlushGroup asks the router to stop delivering this message's group
	// and ACK the siblings instead of spending a rate-limit token and a
	// concurrency slot on each. Only meaningful with ack=true, and only
	// safe when the target already owns the records being pointed at —
	// flushed messages are never delivered.
	FlushGroup *bool `json:"flushGroup,omitempty"`
}

// deferralDelaySeconds is the delay an ack=false response asks for, in whole
// seconds: until notBefore when it is present and parses (rounded up, at
// least 1 — a time already past still means "not now, come straight back"),
// else delaySeconds, else 0 (none named: the pool's deferred curve governs).
func deferralDelaySeconds(r mediationResponse, now time.Time) int {
	if r.NotBefore != nil {
		if t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(*r.NotBefore)); err == nil {
			secs := (t.Sub(now) + time.Second - 1) / time.Second
			return int(min(max(secs, 1), math.MaxInt32))
		}
	}
	if r.DelaySeconds != nil {
		return int(min(*r.DelaySeconds, math.MaxInt32))
	}
	return 0
}

// signWebhook computes the HMAC-SHA256 over `timestamp + payload` and
// returns (signatureHex, timestampStr). MUST byte-match the established
// webhook signing contract, pinned by the shared vectors in
// clients/rust-sdk/tests/fixtures/wire/webhook-signatures.json (checked by
// pkg/fcsdk/webhook/vectors_test.go).
func signWebhook(payload []byte, signingSecret string) (sigHex, ts string) {
	// Millisecond-precision ISO8601 UTC, exactly 3 fractional digits.
	ts = time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	mac := hmac.New(sha256.New, []byte(signingSecret))
	mac.Write([]byte(ts))
	mac.Write(payload)
	return hex.EncodeToString(mac.Sum(nil)), ts
}

// breakerKey derives the circuit-breaker key from a mediation target:
// scheme://host[:port]/path — the query string and fragment stripped.
// Keying by the raw target URL let two requests to the same endpoint that
// differ only in query string (e.g. a per-tenant query param) trip
// independent breakers, so a genuinely dead endpoint never accumulated
// enough failures against any single key to open.
//
// An unparseable target falls back to the raw string: Get still returns *a*
// breaker (consistent with today's behaviour), and a target that fails to
// parse is rejected pre-flight in mediateOnce before any outcome is ever
// recorded against it.
func breakerKey(target string) string {
	u, err := url.Parse(target)
	if err != nil {
		return target
	}
	u.RawQuery = ""
	u.Fragment = ""
	u.RawFragment = ""
	return u.String()
}

// Mediate consults the per-endpoint circuit breaker, delivers with retry, and
// records the breaker outcome in ONE place. Centralising the success/failure
// recording here (rather than per-outcome in the pool) removes the class of bug
// where a single switch arm forgets to record. An open breaker short-circuits:
// no HTTP is attempted and a circuit-open outcome is returned for the pool to DEFER.
func (m *HTTPMediator) Mediate(ctx context.Context, msg *common.Message) common.MediationOutcome {
	cb := m.breakers.Get(cachedBreakerKey(msg.MediationTarget))
	if err := cb.Allow(); err != nil {
		return common.CircuitOpen(int(cb.ResetTimeout().Seconds()))
	}
	outcome := m.deliverWithRetry(ctx, msg)
	if outcome.PreFlight {
		// Rejected before anything went out. A call that was never made says
		// nothing about the target either way, and feeding it in as a success
		// would hold the breaker closed over a host that is down.
		return outcome
	}
	switch outcome.Result {
	case common.MediationSuccess, common.MediationErrorConfig:
		// 4xx is reachable → record a SUCCESS: a config error must not trip the
		// breaker, and must let an open/half-open breaker recover.
		cb.RecordSuccess()
	case common.MediationErrorProcess, common.MediationErrorConnection:
		cb.RecordFailure()
	case common.MediationRateLimited, common.MediationCircuitOpen, common.MediationDeferred:
		// 429 / ack=false: destination healthy, just throttling or deferring —
		// neither success nor failure. CircuitOpen is returned before delivery,
		// so it never reaches here; listed for switch exhaustiveness.
	}
	return outcome
}

// deliverWithRetry delivers the message with retry. Returns the outcome.
func (m *HTTPMediator) deliverWithRetry(ctx context.Context, msg *common.Message) common.MediationOutcome {
	var last common.MediationOutcome
	// MaxRetries is
	// the max TOTAL attempts (default 3), and a delay is taken only between
	// attempts (after attempt 1 and 2 for the default), never after the last.
	attempts := 0
	for {
		last = m.mediateOnce(ctx, msg)

		// Don't retry on success, config errors, rate-limit or ack=false
		// responses. For 429 and deferred the queue applies the requested
		// delay rather than busy-waiting here — the target answered; hitting
		// it again a second later can't change its mind.
		switch last.Result {
		case common.MediationSuccess, common.MediationErrorConfig,
			common.MediationRateLimited, common.MediationDeferred:
			return last
		case common.MediationErrorProcess, common.MediationErrorConnection,
			common.MediationCircuitOpen:
			fallthrough
		default:
			// ErrorProcess / ErrorConnection are retryable; fall through to backoff.
			// (CircuitOpen is returned before the retry loop, so never reaches here.)
		}
		attempts++
		if attempts >= m.cfg.MaxRetries {
			return last
		}

		// Backoff according to configured retry_delays (index = attempts-1).
		delay := 3 * time.Second
		if attempts-1 < len(m.cfg.RetryDelays) {
			delay = m.cfg.RetryDelays[attempts-1]
		}
		select {
		case <-ctx.Done():
			return last
		case <-time.After(delay):
		}
	}
}

func (m *HTTPMediator) mediateOnce(ctx context.Context, msg *common.Message) common.MediationOutcome {
	if msg.MediationType != common.MediationTypeHTTP {
		// ACK-drops every message routed through it, and it is a configuration
		// mistake an operator can fix — so it warns, like the named 4xx codes.
		// Silence here is worse than for a 404: nothing was even attempted.
		reason := fmt.Sprintf("Unsupported mediation type: %s", msg.MediationType)
		m.warnConfig(ctx, WarningError, reason, msg)
		return common.PreFlightError(reason)
	}

	payload, err := marshalMediationBody(msg)
	if err != nil {
		return common.PreFlightError(fmt.Sprintf("payload marshal: %v", err))
	}

	// The overall request deadline (formerly Client.Timeout): covers dial,
	// headers and the body read, so the context lives until mediateOnce
	// returns (the body is closed by the defer below, before this cancel).
	reqCtx := ctx
	if m.cfg.Timeout > 0 {
		var cancel context.CancelFunc
		reqCtx, cancel = context.WithTimeout(ctx, m.cfg.Timeout)
		defer cancel()
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, msg.MediationTarget, bytes.NewReader(payload))
	if err != nil {
		// http.NewRequestWithContext parses the target URL itself and fails
		// here for a target string that is unparseable outright (invalid
		// percent-encoding, invalid control characters, ...) — a stricter
		// rejection than HostKeyFromURL's "parses fine but has no host"
		// below. Same class as that one: a configuration mistake an
		// operator can fix, permanent (retrying an unparseable string
		// cannot make it parse), and no call was ever made so the breaker
		// must not be touched either way.
		reason := fmt.Sprintf("invalid mediation target URL: %v", err)
		m.warnConfig(ctx, WarningError, reason, msg)
		return common.PreFlightError(reason)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	if msg.SigningSecret != nil {
		sig, ts := signWebhook(payload, *msg.SigningSecret)
		req.Header.Set(SignatureHeader, sig)
		req.Header.Set(TimestampHeader, ts)
	}
	if msg.AuthToken != nil {
		req.Header.Set("Authorization", "Bearer "+*msg.AuthToken)
	}

	host, err := cachedHostKey(msg.MediationTarget)
	if err != nil {
		// Same class as an unsupported mediation type: every message routed
		// here is ACK-dropped, and the cause is a configuration mistake an
		// operator can fix. It must not pass silently.
		reason := fmt.Sprintf("invalid mediation target URL: %v", err)
		m.warnConfig(ctx, WarningError, reason, msg)
		return common.PreFlightError(reason)
	}
	guard := m.pools.Acquire(host)
	defer guard.Release()

	resp, err := guard.Client().Do(req)
	if err != nil {
		// Connection-level failures (DNS, refused, timeout) MUST log: unlike
		// HTTP-status failures below they produce no response, and a silently
		// unreachable target otherwise leaves no log evidence at all while
		// every message retries in-pipeline.
		mediationLogger(ctx, msg).Warn("delivery request failed", "target", msg.MediationTarget, "err", err)
		// Map common error types.
		var netErr interface{ Timeout() bool }
		if errors.As(err, &netErr) && netErr.Timeout() {
			return common.ErrorConnection("Request timeout")
		}
		return common.ErrorConnection(fmt.Sprintf("Request failed: %v", err))
	}
	defer resp.Body.Close()
	m.recordProto(resp.Proto)

	status := resp.StatusCode
	switch {
	case status >= 200 && status < 300:
		// Parse {"ack": false, "delaySeconds": N}: the target is healthy but
		// wants this message later (e.g. blocked record) — defer it with no
		// in-pipeline retry. delaySeconds is a floor on the pool's deferred
		// backoff curve; absent, the curve alone (5s ramping to 60s) governs.
		body, err := io.ReadAll(resp.Body)
		if err == nil && len(body) > 0 {
			var r mediationResponse
			if err := json.Unmarshal(body, &r); err == nil {
				if r.Ack != nil && !*r.Ack {
					out := common.Deferred(deferralDelaySeconds(r, time.Now()), "Target returned ack=false")
					out.StatusCode = status
					return out
				}
				// {"ack": true, "flushGroup": true}: delivered, and the
				// target wants this message's whole group suppressed.
				// delaySeconds (when present) sets the suppression window.
				if r.FlushGroup != nil && *r.FlushGroup {
					out := common.Success(status)
					out.FlushGroup = true
					if r.DelaySeconds != nil {
						out.DelaySeconds = int(*r.DelaySeconds)
					}
					return out
				}
			}
		}
		return common.Success(status)

	case status >= 300 && status < 400:
		// A redirect the client did not follow. Permanent, not retryable: the
		// target will answer identically every time, so the previous fall-through
		// to the retryable default arm meant retrying a 301 for ever — and
		// reporting status 0 while doing it.
		//
		// NOT fixed by following redirects instead: 301/302/303 downgrade POST
		// to GET and drop the body, so the target would receive nothing and the
		// router would record a success.
		reason := fmt.Sprintf("HTTP %d: redirect not followed — target misconfigured", status)
		m.warnConfig(ctx, WarningError, reason, msg)
		return common.ErrorConfig(status, reason)

	case status == 400:
		m.warnConfig(ctx, WarningError, "HTTP 400: Bad request", msg)
		return common.ErrorConfig(status, "HTTP 400: Bad request")

	case status == 401 || status == 403:
		m.warnConfig(ctx, WarningError, fmt.Sprintf("HTTP %d: Auth error", status), msg)
		return common.ErrorConfig(status, fmt.Sprintf("HTTP %d: Auth error", status))

	case status == 404:
		m.warnConfig(ctx, WarningError, "HTTP 404: Not found", msg)
		return common.ErrorConfig(status, "HTTP 404: Not found")

	case status == 429:
		// Retry-After in seconds; 30s when absent or not a number. An
		// HTTP-date is deliberately not parsed here: the cross-implementation
		// conformance corpus (rate-limited-ignores-unparseable-retry-after)
		// pins the 30s fallback for it.
		retryAfter := 30
		if v := resp.Header.Get("Retry-After"); v != "" {
			if n, err := strconv.Atoi(v); err == nil {
				retryAfter = n
			}
		}
		mediationLogger(ctx, msg).Warn("rate limited by target", "retry_after", retryAfter)
		return common.RateLimited(retryAfter)

	case status == 501:
		// Deliberately ACKed, not released, despite being a 5xx. The other 5xx
		// codes mean "couldn't reach a working app" and go back to the broker to
		// be retried until it recovers; 501 means the app was reached and does
		// not implement this endpoint. Retrying that cannot start working, so it
		// is terminal like a 4xx. Raised as CRITICAL because it is a deployment
		// or routing mistake, not a runtime fault.
		m.warnConfig(ctx, WarningCritical, "HTTP 501: Not implemented", msg)
		return common.ErrorConfig(status, "HTTP 501: Not implemented")

	case status == 502 || status == 503 || status == 504:
		// "Target unavailable": never reached a working app — a dead gateway,
		// an overloaded backend, an upstream timeout. Nothing about the
		// message is wrong, so hold at the broker with backoff (ErrorProcess,
		// the retryable path) rather than dropping it. Same class as a
		// transport failure (see the connection-error branch above).
		mediationLogger(ctx, msg).Warn("server error from target", "status", status, "target", msg.MediationTarget)
		out := common.ErrorProcess(30, fmt.Sprintf("HTTP %d: Server error", status))
		out.StatusCode = status
		return out

	case status >= 400 && status < 500:
		// Every 4xx is a permanent ACK-drop, so every 4xx must warn — the
		// warning is the deleted message's only trace. Naming 400/401/403/404
		// individually and leaving the rest to a log line meant an operator
		// heard about a 404 and not about a 422, for identical consequences.
		reason := fmt.Sprintf("HTTP %d: Client error", status)
		m.warnConfig(ctx, WarningError, reason, msg)
		return common.ErrorConfig(status, reason)

	case status >= 500:
		// Every 5xx OTHER than 501/502/503/504 (500, 505, 506, ...): the app
		// was reached and answered — with a fault, but it ran — so retrying
		// the same message unchanged cannot help. Permanent ACK-drop like a
		// 4xx, with the same warning treatment 4xx gets: the warning is the
		// deleted message's only trace.
		reason := fmt.Sprintf("HTTP %d: Server error", status)
		m.warnConfig(ctx, WarningError, reason, msg)
		return common.ErrorConfig(status, reason)

	default:
		mediationLogger(ctx, msg).Warn("unexpected status from target", "status", status)
		return common.ErrorProcess(30, fmt.Sprintf("HTTP %d: Unexpected status", status))
	}
}
