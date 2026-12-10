// Package router is the FlowCatalyst message router (fc-router). It consumes messages
// from per-pool queue consumers, applies rate limits and circuit
// breakers, and delivers via HTTP webhook (with HMAC-SHA256 signing).
package router

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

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

	// protoH2/protoH1 are lock-free fast-path counters for the two common
	// negotiated protocols; protoCounts catches any other value (e.g. HTTP/1.0,
	// HTTP/3.0) without allocating on the hot path.
	protoH2     atomic.Uint64
	protoH1     atomic.Uint64
	protoCounts sync.Map // string -> *atomic.Uint64

	// hmacPools caches per-secret HMAC-SHA256 pools scoped to this mediator
	// with bounded size and idle eviction so rotated/deleted secrets are not
	// pinned for the lifetime of the process.
	hmacPools hmacPoolCache
}

// recordProto increments the counter for proto (resp.Proto). Called for
// every response actually received, regardless of status code — the
// count answers "what protocol did deliveries negotiate", not "how many
// succeeded".
func (m *HTTPMediator) recordProto(proto string) {
	switch proto {
	case "HTTP/2.0":
		m.protoH2.Add(1)
		return
	case "HTTP/1.1":
		m.protoH1.Add(1)
		return
	}
	if v, ok := m.protoCounts.Load(proto); ok {
		v.(*atomic.Uint64).Add(1)
		return
	}
	v, _ := m.protoCounts.LoadOrStore(proto, new(atomic.Uint64))
	v.(*atomic.Uint64).Add(1)
}

// ProtoCounts returns a snapshot of negotiated-protocol counts, e.g.
// {"HTTP/2.0": 41, "HTTP/1.1": 2}.
func (m *HTTPMediator) ProtoCounts() map[string]uint64 {
	out := make(map[string]uint64, 2)
	if n := m.protoH2.Load(); n > 0 {
		out["HTTP/2.0"] = n
	}
	if n := m.protoH1.Load(); n > 0 {
		out["HTTP/1.1"] = n
	}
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
	m.hmacPools.clear()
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

// schemeRoundTripper dispatches an outbound request to one of two stdlib
// *http.Transport instances by URL scheme. Go's http.Transport.Protocols only
// uses unencrypted HTTP/2 (h2c) for http:// URLs when HTTP1 is disabled;
// keeping a dedicated h2c transport for http:// and an ALPN transport (HTTP/2
// with HTTP/1.1 fallback) for https:// preserves both behaviours with no
// silent downgrade on http://: an h2c target that only speaks HTTP/1.1 fails
// with a protocol error rather than falling back.
type schemeRoundTripper struct {
	h2c   *http.Transport // UnencryptedHTTP2-only transport, scheme "http"
	other *http.Transport // ALPN-negotiated HTTP/2 + HTTP/1.1 transport, scheme "https"
}

func (t *schemeRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL != nil && req.URL.Scheme == "http" && t.h2c != nil {
		return t.h2c.RoundTrip(req)
	}
	return t.other.RoundTrip(req)
}

func (t *schemeRoundTripper) CloseIdleConnections() {
	if t.h2c != nil {
		t.h2c.CloseIdleConnections()
	}
	if t.other != nil {
		t.other.CloseIdleConnections()
	}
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
			var p http.Protocols
			p.SetHTTP1(true)
			transport.Protocols = &p
		} else {
			// StrictMaxConcurrentRequests stays false (the default). With it
			// true, the server's advertised SETTINGS_MAX_CONCURRENT_STREAMS
			// queues excess streams on one connection rather than opening
			// additional connections. Left false, the client opens extra
			// connections as needed to stay under the server's limit. See
			// TestMediatorDoesNotWedgeWhenInFlightExceedsServerStreamLimit.
			h2cfg := &http.HTTP2Config{
				StrictMaxConcurrentRequests: false,
				SendPingTimeout:             cfg.HTTP2ReadIdleTimeout,
				PingTimeout:                 cfg.HTTP2PingTimeout,
			}
			var tlsProtos http.Protocols
			tlsProtos.SetHTTP1(true)
			tlsProtos.SetHTTP2(true)
			transport.Protocols = &tlsProtos
			transport.HTTP2 = h2cfg

			// h2c (cleartext, prior-knowledge) via stdlib Transport.Protocols.
			var h2cProtos http.Protocols
			h2cProtos.SetUnencryptedHTTP2(true)
			h2cTransport := &http.Transport{
				DialContext:         dialer.DialContext,
				MaxIdleConnsPerHost: 10,
				IdleConnTimeout:     90 * time.Second,
				Protocols:           &h2cProtos,
				HTTP2:               h2cfg,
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
	Ack          *bool   `json:"ack,omitzero"`
	DelaySeconds *uint32 `json:"delaySeconds,omitzero"`
	// NotBefore (RFC 3339) is, with ack=false, WHEN the target wants the
	// message back: redelivered no earlier than this instant. It takes
	// precedence over delaySeconds, which a target may send beside it for a
	// router that predates it. Unparseable = absent.
	NotBefore *string `json:"notBefore,omitzero"`
	// FlushGroup asks the router to stop delivering this message's group
	// and ACK the siblings instead of spending a rate-limit token and a
	// concurrency slot on each. Only meaningful with ack=true, and only
	// safe when the target already owns the records being pointed at —
	// flushed messages are never delivered.
	FlushGroup *bool `json:"flushGroup,omitzero"`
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

var (
	// Pre-canonicalized header keys and immutable single-value slices avoid
	// Header.Set's canonicalization scan and per-request slice allocations.
	canonicalSignatureHeader = textproto.CanonicalMIMEHeaderKey(SignatureHeader)
	canonicalTimestampHeader = textproto.CanonicalMIMEHeaderKey(TimestampHeader)
	headerContentTypeJSON    = []string{"application/json"}
	headerAcceptJSON         = []string{"application/json"}

	ackTrueCompact = []byte(`{"ack":true}`)
	ackTrueSpaced  = []byte(`{"ack": true}`)
)

const (
	// maxMediationResponseBytes bounds 2xx body reads so an unexpectedly large
	// target response cannot exhaust router memory.
	maxMediationResponseBytes = 1 << 20
	// non2xxDrainBytes is the amount of a non-2xx body drained before Close so
	// HTTP/1.1 keep-alive connections can be reused without reading unbounded bodies.
	non2xxDrainBytes = 4 << 10

	defaultMaxWebhookHMACPools = 4096
	defaultWebhookHMACIdleTTL  = 15 * time.Minute
	defaultWebhookHMACSweepGap = 5 * time.Minute
)

type hmacPoolEntry struct {
	pool       *sync.Pool
	lastUsedNs atomic.Int64
}

// hmacPoolCache is a bounded, idle-evicting cache of per-secret HMAC-SHA256
// sync.Pools. Lookups are lock-free via sync.Map; insertions and evictions
// serialize on mu so count stays exact and rotated/deleted secrets are
// reclaimed instead of pinned for the life of the process.
type hmacPoolCache struct {
	maxEntries int
	idleTTL    time.Duration
	sweepGap   time.Duration

	pools     sync.Map     // string -> *hmacPoolEntry
	lastSweep atomic.Int64 // UnixNano of the last idle sweep

	mu    sync.Mutex // guards Store/Delete and count transitions
	count atomic.Int64
}

func (c *hmacPoolCache) effectiveMaxEntries() int {
	if c.maxEntries > 0 {
		return c.maxEntries
	}
	return defaultMaxWebhookHMACPools
}

func (c *hmacPoolCache) effectiveIdleTTL() time.Duration {
	if c.idleTTL > 0 {
		return c.idleTTL
	}
	return defaultWebhookHMACIdleTTL
}

func (c *hmacPoolCache) effectiveSweepGap() time.Duration {
	if c.sweepGap > 0 {
		return c.sweepGap
	}
	return defaultWebhookHMACSweepGap
}

func (c *hmacPoolCache) get(secret string, nowNs int64) *sync.Pool {
	if v, ok := c.pools.Load(secret); ok {
		e := v.(*hmacPoolEntry)
		if nowNs-e.lastUsedNs.Load() >= int64(time.Second) {
			e.lastUsedNs.Store(nowNs)
		}
		c.maybeSweepIdle(nowNs)
		return e.pool
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if v, ok := c.pools.Load(secret); ok {
		e := v.(*hmacPoolEntry)
		if nowNs > e.lastUsedNs.Load() {
			e.lastUsedNs.Store(nowNs)
		}
		return e.pool
	}
	maxEntries := c.effectiveMaxEntries()
	if c.count.Load() >= int64(maxEntries) {
		c.evictLocked(nowNs, maxEntries)
	}
	key := []byte(secret)
	e := &hmacPoolEntry{
		pool: &sync.Pool{New: func() any { return hmac.New(sha256.New, key) }},
	}
	e.lastUsedNs.Store(nowNs)
	c.pools.Store(secret, e)
	c.count.Add(1)
	if c.lastSweep.Load() == 0 {
		c.lastSweep.Store(nowNs)
	}
	return e.pool
}

func (c *hmacPoolCache) maybeSweepIdle(nowNs int64) {
	gap := int64(c.effectiveSweepGap())
	last := c.lastSweep.Load()
	if last == 0 {
		c.lastSweep.CompareAndSwap(0, nowNs)
		return
	}
	if nowNs-last < gap {
		return
	}
	if c.lastSweep.CompareAndSwap(last, nowNs) {
		c.mu.Lock()
		c.evictIdleLocked(nowNs, int64(c.effectiveIdleTTL()))
		c.mu.Unlock()
	}
}

func (c *hmacPoolCache) evictIdleLocked(nowNs, ttlNs int64) {
	c.pools.Range(func(k, v any) bool {
		e := v.(*hmacPoolEntry)
		if nowNs-e.lastUsedNs.Load() >= ttlNs {
			c.pools.Delete(k)
			c.count.Add(-1)
		}
		return true
	})
}

func (c *hmacPoolCache) evictLocked(nowNs int64, maxEntries int) {
	c.evictIdleLocked(nowNs, int64(c.effectiveIdleTTL()))
	cur := int(c.count.Load())
	if cur < maxEntries {
		return
	}
	type candidate struct {
		key        string
		lastUsedNs int64
	}
	candidates := make([]candidate, 0, cur)
	c.pools.Range(func(k, v any) bool {
		candidates = append(candidates, candidate{
			key:        k.(string),
			lastUsedNs: v.(*hmacPoolEntry).lastUsedNs.Load(),
		})
		return true
	})
	slices.SortFunc(candidates, func(a, b candidate) int {
		if a.lastUsedNs < b.lastUsedNs {
			return -1
		}
		if a.lastUsedNs > b.lastUsedNs {
			return 1
		}
		return strings.Compare(a.key, b.key)
	})
	// Free at least 10% headroom (minimum 1) so steady-state rotation past the
	// cap does not re-scan on every new secret.
	toEvict := min(max(maxEntries/10, cur-maxEntries+1, 1), len(candidates))
	for i := range toEvict {
		c.pools.Delete(candidates[i].key)
		c.count.Add(-1)
	}
}

func (c *hmacPoolCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pools.Range(func(k, _ any) bool {
		c.pools.Delete(k)
		return true
	})
	c.count.Store(0)
	c.lastSweep.Store(0)
}

func (c *hmacPoolCache) len() int64 { return c.count.Load() }

// signWebhook computes the HMAC-SHA256 over `timestamp + payload` and
// returns (signatureHex, timestampStr). MUST byte-match the established
// webhook signing contract, pinned by the shared vectors in
// clients/rust-sdk/tests/fixtures/wire/webhook-signatures.json (checked by
// pkg/fcsdk/webhook/vectors_test.go).
func (m *HTTPMediator) signWebhook(payload []byte, signingSecret string) (sigHex, ts string) {
	// Millisecond-precision ISO8601 UTC, exactly 3 fractional digits.
	now := time.Now().UTC()
	var tsBuf [24]byte
	tsBytes := now.AppendFormat(tsBuf[:0], "2006-01-02T15:04:05.000Z")

	pool := m.hmacPools.get(signingSecret, now.UnixNano())
	mac := pool.Get().(hash.Hash)
	mac.Reset()
	mac.Write(tsBytes)
	mac.Write(payload)
	var sumBuf [sha256.Size]byte
	sum := mac.Sum(sumBuf[:0])
	pool.Put(mac)
	var hexBuf [sha256.Size * 2]byte
	hex.Encode(hexBuf[:], sum)
	return string(hexBuf[:]), string(tsBytes)
}

// readMediationBody reads a 2xx response body into stackBuf without heap
// allocation for responses <= len(stackBuf), falling back to a bounded
// heap read up to maxMediationResponseBytes for larger payloads.
func readMediationBody(r io.Reader, stackBuf *[512]byte) (body []byte, drained bool, err error) {
	n := 0
	for n < len(stackBuf) {
		nr, rerr := r.Read(stackBuf[n:])
		n += nr
		if rerr == io.EOF {
			return stackBuf[:n], true, nil
		}
		if rerr != nil {
			return nil, false, rerr
		}
	}
	var extra [1]byte
	nr, rerr := r.Read(extra[:])
	if nr == 0 && errors.Is(rerr, io.EOF) {
		return stackBuf[:], true, nil
	}
	if rerr != nil && !errors.Is(rerr, io.EOF) {
		return nil, false, rerr
	}
	if errors.Is(rerr, io.EOF) {
		out := make([]byte, len(stackBuf)+nr)
		copy(out, stackBuf[:])
		copy(out[len(stackBuf):], extra[:nr])
		return out, true, nil
	}
	rest, rerr := io.ReadAll(io.LimitReader(r, maxMediationResponseBytes-int64(len(stackBuf)+nr)))
	if rerr != nil {
		return nil, false, rerr
	}
	out := make([]byte, len(stackBuf)+nr+len(rest))
	copy(out, stackBuf[:])
	copy(out[len(stackBuf):], extra[:nr])
	copy(out[len(stackBuf)+nr:], rest)
	return out, len(out) < maxMediationResponseBytes, nil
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
	target := cachedTarget(msg.MediationTarget)
	cb := m.breakers.Get(target.breakerKey)
	if err := cb.Allow(); err != nil {
		return common.CircuitOpen(int(cb.ResetTimeout().Seconds()))
	}
	outcome := m.deliverWithRetry(ctx, msg, target)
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
func (m *HTTPMediator) deliverWithRetry(ctx context.Context, msg *common.Message, target *parsedTarget) common.MediationOutcome {
	var last common.MediationOutcome
	// MaxRetries is
	// the max TOTAL attempts (default 3), and a delay is taken only between
	// attempts (after attempt 1 and 2 for the default), never after the last.
	attempts := 0
	for {
		last = m.mediateOnce(ctx, msg, target)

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

func (m *HTTPMediator) mediateOnce(ctx context.Context, msg *common.Message, target *parsedTarget) common.MediationOutcome {
	if msg.MediationType != common.MediationTypeHTTP {
		// ACK-drops every message routed through it, and it is a configuration
		// mistake an operator can fix — so it warns, like the named 4xx codes.
		// Silence here is worse than for a 404: nothing was even attempted.
		reason := fmt.Sprintf("Unsupported mediation type: %s", msg.MediationType)
		m.warnConfig(ctx, WarningError, reason, msg)
		return common.PreFlightError(reason)
	}

	if target == nil {
		target = cachedTarget(msg.MediationTarget)
	}
	if target.parseErr != nil {
		reason := fmt.Sprintf("invalid mediation target URL: %v", target.parseErr)
		m.warnConfig(ctx, WarningError, reason, msg)
		return common.PreFlightError(reason)
	}
	if target.hostErr != nil {
		reason := fmt.Sprintf("invalid mediation target URL: %v", target.hostErr)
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

	// Clone the cached *url.URL on the stack so net/http cannot mutate shared
	// state while avoiding url.Parse on every delivery.
	u := *target.reqURL
	if target.reqURL.User != nil {
		ui := *target.reqURL.User
		u.User = &ui
	}
	hdrCap := 2
	if msg.SigningSecret != nil {
		hdrCap += 2
	}
	if msg.AuthToken != nil {
		hdrCap++
	}
	hdr := make(http.Header, hdrCap)
	hdr["Content-Type"] = headerContentTypeJSON
	hdr["Accept"] = headerAcceptJSON
	if msg.SigningSecret != nil {
		sig, ts := m.signWebhook(payload, *msg.SigningSecret)
		hdr[canonicalSignatureHeader] = []string{sig}
		hdr[canonicalTimestampHeader] = []string{ts}
	}
	if msg.AuthToken != nil {
		hdr["Authorization"] = []string{"Bearer " + *msg.AuthToken}
	}
	rawReq := http.Request{
		Method:        http.MethodPost,
		URL:           &u,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        hdr,
		Body:          io.NopCloser(bytes.NewReader(payload)),
		ContentLength: int64(len(payload)),
		GetBody: func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(payload)), nil
		},
		Host: u.Host,
	}
	req := rawReq.WithContext(reqCtx)

	hostPool, slot := m.pools.acquireSlot(target.host)
	defer hostPool.releaseSlot(slot)

	resp, err := slot.client.Do(req)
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
	bodyDrained := false
	defer func() {
		if !bodyDrained {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, non2xxDrainBytes))
		}
		_ = resp.Body.Close()
	}()
	m.recordProto(resp.Proto)

	status := resp.StatusCode
	switch {
	case status >= 200 && status < 300:
		// Parse {"ack": false, "delaySeconds": N}: the target is healthy but
		// wants this message later (e.g. blocked record) — defer it with no
		// in-pipeline retry. delaySeconds is a floor on the pool's deferred
		// backoff curve; absent, the curve alone (5s ramping to 60s) governs.
		var stackBuf [512]byte
		body, drained, err := readMediationBody(resp.Body, &stackBuf)
		bodyDrained = drained
		if err == nil && len(body) > 0 {
			trimmed := bytes.TrimSpace(body)
			if len(trimmed) == 0 || bytes.Equal(trimmed, ackTrueCompact) || bytes.Equal(trimmed, ackTrueSpaced) {
				return common.Success(status)
			}
			var r mediationResponse
			if err := json.Unmarshal(trimmed, &r); err == nil {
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
