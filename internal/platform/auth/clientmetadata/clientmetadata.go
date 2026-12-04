// Package clientmetadata resolves OAuth clients that are identified by a URL:
// Client ID Metadata Documents (draft-ietf-oauth-client-id-metadata-document,
// the registration the MCP authorization specification prefers;
// docs/mcp-auth-spec.md section 4). The platform stores nothing about such a
// client: it fetches the JSON document the client_id names, checks it, and
// keeps it in memory for a while.
//
// The fetch is the security-sensitive part. The URL is chosen by whoever
// starts an authorization, so it is a server-side request primitive unless it
// is fenced: https only, the connection through netguard's strict policy (the
// address checked after DNS resolution, at dial time), no redirects, no proxy,
// a size and a time limit, a bound on concurrent fetches, and a short pause
// after a failure.
package clientmetadata

import (
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/flowcatalyst/flowcatalyst-go/internal/netguard"
)

// Limits (docs/mcp-auth-spec.md sections 4.3 and 4.4).
const (
	// MaxClientIDLength is the longest client identifier URL accepted: the
	// width of the sign-in state's oauth_client_id column.
	MaxClientIDLength = 200
	maxBodyBytes      = 5120
	fetchTimeout      = 5 * time.Second
	maxConcurrent     = 8
	minTTL            = 5 * time.Minute
	maxTTL            = 24 * time.Hour
	defaultTTL        = 10 * time.Minute
	maxEntries        = 5000
	failurePause      = 30 * time.Second
	maxNameLength     = 100
	maxRedirectURIs   = 10
	maxRedirectLength = 500
	userAgent         = "FlowCatalyst-ClientMetadata/1"
)

// ErrInvalid: the client_id is not an acceptable client identifier URL, or
// the document breaks a rule (or answered 4xx). The client is unknown:
// invalid_client.
var ErrInvalid = errors.New("invalid client metadata")

// ErrUnavailable: the document could not be read now (a timeout, a network
// error, a 5xx, the concurrency limit, or the pause after a failure). Answer
// temporarily_unavailable.
var ErrUnavailable = errors.New("client metadata document unavailable")

// Config is the operator's switch and its limits (docs/mcp-auth-spec.md 4.2).
type Config struct {
	// Enabled is FC_OAUTH_CLIENT_METADATA_DOCUMENTS. Off, no URL is a client.
	Enabled bool
	// Hosts is FC_OAUTH_CLIENT_METADATA_HOSTS: host patterns (path.Match, so
	// "*" matches within a label) a document may come from. Empty: any public
	// host.
	Hosts []string
	// AllowLoopback is FC_OAUTH_CLIENT_METADATA_ALLOW_LOOPBACK: a document may
	// be fetched over http from a loopback host. Development only.
	AllowLoopback bool
	// PlatformOrigin is the platform's own origin (scheme://host[:port],
	// lower case, no default port); a client identifier on it is refused.
	PlatformOrigin string
}

// Client is a resolved metadata client: what the document says, after the
// checks.
type Client struct {
	// ClientID is the URL, exactly as given.
	ClientID string
	// Name is the document's client_name: the client's own claim, shown as
	// such.
	Name string
	// RedirectURIs are compared exactly, except a loopback one, whose port
	// may differ.
	RedirectURIs []string
	// Refresh: the document lists the refresh_token grant.
	Refresh bool
}

type entry struct {
	client  *Client
	expires time.Time
	elem    *list.Element
}

type call struct {
	done   chan struct{}
	client *Client
	err    error
}

type failure struct {
	until time.Time
	err   error
}

// Resolver fetches, checks and caches metadata documents. Safe for concurrent
// use.
type Resolver struct {
	cfg    Config
	client *http.Client
	now    func() time.Time
	sem    chan struct{}

	mu       sync.Mutex
	cache    map[string]*entry
	order    *list.List // cache keys, oldest first
	inflight map[string]*call
	failed   map[string]failure
}

// Option adjusts a Resolver.
type Option func(*Resolver)

// WithClock sets the clock (tests).
func WithClock(now func() time.Time) Option { return func(r *Resolver) { r.now = now } }

// New builds a Resolver. The HTTP client dials through netguard: public
// addresses only, loopback only with the allowance, never link-local,
// metadata, private or CGNAT; no proxy from the environment, no redirects.
func New(cfg Config, opts ...Option) *Resolver {
	policy := &netguard.Policy{AllowLoopback: cfg.AllowLoopback}
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           policy.DialContext(&net.Dialer{Timeout: fetchTimeout}),
		TLSHandshakeTimeout:   fetchTimeout,
		ResponseHeaderTimeout: fetchTimeout,
		MaxIdleConns:          maxConcurrent,
		IdleConnTimeout:       30 * time.Second,
		DisableCompression:    true,
	}
	r := &Resolver{
		cfg: cfg,
		client: &http.Client{
			Transport: transport,
			Timeout:   fetchTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		now:      time.Now,
		sem:      make(chan struct{}, maxConcurrent),
		cache:    map[string]*entry{},
		order:    list.New(),
		inflight: map[string]*call{},
		failed:   map[string]failure{},
	}
	for _, o := range opts {
		o(r)
	}
	return r
}

// Enabled reports the operator's switch. A nil Resolver is off.
func (r *Resolver) Enabled() bool { return r != nil && r.cfg.Enabled }

// IsCandidate reports whether clientID is to be treated as a metadata client
// when no registered client has that id: the switch is on and it is an https
// URL (or an http one, with the loopback allowance).
func (r *Resolver) IsCandidate(clientID string) bool {
	if !r.Enabled() {
		return false
	}
	return strings.HasPrefix(clientID, "https://") ||
		(r.cfg.AllowLoopback && strings.HasPrefix(clientID, "http://"))
}

// ValidateClientID checks the client identifier URL rules (draft section 3,
// docs/mcp-auth-spec.md section 4.3). The URL is never normalised.
func (r *Resolver) ValidateClientID(clientID string) error {
	if len(clientID) > MaxClientIDLength {
		return fmt.Errorf("the client_id is longer than %d characters", MaxClientIDLength)
	}
	for _, c := range clientID {
		if c <= ' ' || c == 0x7f || c == '\\' {
			return errors.New("the client_id contains a space, a control character or a backslash")
		}
	}
	u, err := url.Parse(clientID)
	if err != nil || u.Opaque != "" || u.Host == "" {
		return errors.New("the client_id is not an absolute URL")
	}
	host := strings.ToLower(u.Hostname())
	switch {
	case u.User != nil:
		return errors.New("the client_id has user information")
	case u.RawQuery != "" || u.ForceQuery:
		return errors.New("the client_id has a query")
	case strings.Contains(clientID, "#"):
		return errors.New("the client_id has a fragment")
	case u.Path == "" || u.Path == "/":
		return errors.New("the client_id has no path")
	}
	for seg := range strings.SplitSeq(u.EscapedPath(), "/") {
		dec, err := url.PathUnescape(seg)
		if err != nil || dec == "." || dec == ".." {
			return errors.New("the client_id has a dot segment")
		}
	}
	loopbackName := host == "localhost" || strings.HasSuffix(host, ".localhost")
	ip, ipErr := netip.ParseAddr(host)
	isLoopback := loopbackName || (ipErr == nil && ip.Unmap().IsLoopback())
	switch u.Scheme {
	case "https":
	case "http":
		if !r.cfg.AllowLoopback || !isLoopback {
			return errors.New("the client_id must be an https URL")
		}
	default:
		return errors.New("the client_id must be an https URL")
	}
	if loopbackName && !r.cfg.AllowLoopback {
		return errors.New("the client_id names this machine")
	}
	if ipErr == nil {
		if err := (&netguard.Policy{AllowLoopback: r.cfg.AllowLoopback}).CheckIP(ip); err != nil {
			return errors.New("the client_id's address is not a public one")
		}
	}
	if r.cfg.PlatformOrigin != "" && originOf(u) == r.cfg.PlatformOrigin {
		return errors.New("the client_id is on the platform's own origin")
	}
	if len(r.cfg.Hosts) > 0 && !slices.ContainsFunc(r.cfg.Hosts, func(p string) bool { return hostMatches(p, host) }) {
		return errors.New("the client_id's host is not among the hosts the operator allows")
	}
	return nil
}

// hostMatches matches host against a pattern label by label: "*" matches
// within one label (path.Match), so "*.example.com" is one label deep.
func hostMatches(pattern, host string) bool {
	pl := strings.Split(strings.ToLower(pattern), ".")
	hl := strings.Split(host, ".")
	if len(pl) != len(hl) {
		return false
	}
	for i := range pl {
		if ok, _ := path.Match(pl[i], hl[i]); !ok {
			return false
		}
	}
	return true
}

// originOf is u's origin in the form PlatformOrigin uses.
func originOf(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	port := u.Port()
	if (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" {
		host += ":" + port
	}
	return strings.ToLower(u.Scheme) + "://" + host
}

// Resolve returns the client clientID names: from the cache, from a fetch
// already under way, or by fetching the document. Errors wrap ErrInvalid or
// ErrUnavailable.
func (r *Resolver) Resolve(ctx context.Context, clientID string) (*Client, error) {
	if !r.Enabled() {
		return nil, fmt.Errorf("%w: client metadata documents are turned off", ErrInvalid)
	}
	if err := r.ValidateClientID(clientID); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalid, err.Error())
	}
	now := r.now()
	r.mu.Lock()
	cached := r.cache[clientID]
	if cached != nil && now.Before(cached.expires) {
		r.mu.Unlock()
		return cached.client, nil
	}
	if c, ok := r.inflight[clientID]; ok {
		r.mu.Unlock()
		select {
		case <-c.done:
			return c.client, c.err
		case <-ctx.Done():
			return nil, fmt.Errorf("%w: %s", ErrUnavailable, ctx.Err().Error())
		}
	}
	if f, ok := r.failed[clientID]; ok && now.Before(f.until) {
		r.mu.Unlock()
		if cached != nil && errors.Is(f.err, ErrUnavailable) {
			return cached.client, nil
		}
		return nil, f.err
	}
	select {
	case r.sem <- struct{}{}:
	default:
		r.mu.Unlock()
		if cached != nil {
			return cached.client, nil
		}
		return nil, fmt.Errorf("%w: too many documents are being fetched", ErrUnavailable)
	}
	c := &call{done: make(chan struct{})}
	r.inflight[clientID] = c
	r.mu.Unlock()

	// The fetch is not tied to this request's cancellation: others may be
	// waiting for it. It has its own deadline.
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fetchTimeout)
	client, ttl, err := r.fetch(fctx, clientID)
	cancel()
	<-r.sem

	r.mu.Lock()
	delete(r.inflight, clientID)
	if err == nil {
		r.store(clientID, client, r.now().Add(ttl))
		delete(r.failed, clientID)
	} else {
		r.fail(clientID, err)
		if errors.Is(err, ErrInvalid) {
			r.evict(clientID)
		} else if cached != nil {
			// A transient failure does not discard a document still held.
			client, err = cached.client, nil
		}
	}
	c.client, c.err = client, err
	close(c.done)
	r.mu.Unlock()
	return client, err
}

// store caches a document; the oldest entry goes first past maxEntries.
// r.mu is held.
func (r *Resolver) store(id string, c *Client, expires time.Time) {
	if e, ok := r.cache[id]; ok {
		r.order.Remove(e.elem)
	}
	r.cache[id] = &entry{client: c, expires: expires, elem: r.order.PushBack(id)}
	for r.order.Len() > maxEntries {
		oldest := r.order.Front()
		r.order.Remove(oldest)
		delete(r.cache, oldest.Value.(string)) //nolint:forcetypeassert // only strings are pushed
	}
}

// evict drops a cached document. r.mu is held.
func (r *Resolver) evict(id string) {
	if e, ok := r.cache[id]; ok {
		r.order.Remove(e.elem)
		delete(r.cache, id)
	}
}

// fail remembers a failure for the pause; the map stays bounded. r.mu is held.
func (r *Resolver) fail(id string, err error) {
	now := r.now()
	if len(r.failed) >= maxEntries {
		for k, f := range r.failed {
			if !now.Before(f.until) {
				delete(r.failed, k)
			}
		}
		if len(r.failed) >= maxEntries {
			clear(r.failed)
		}
	}
	r.failed[id] = failure{until: now.Add(failurePause), err: err}
}

// fetch reads and checks one document, and says how long it may be kept.
func (r *Resolver) fetch(ctx context.Context, clientID string) (*Client, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, clientID, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("%w: %s", ErrInvalid, "the client_id cannot be fetched")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	resp, err := r.client.Do(req)
	if err != nil {
		if errors.Is(err, netguard.ErrBlocked) {
			return nil, 0, fmt.Errorf("%w: the client_id's host resolves to an address that is not a public one", ErrInvalid)
		}
		return nil, 0, fmt.Errorf("%w: the document could not be fetched", ErrUnavailable)
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode >= 500:
		return nil, 0, fmt.Errorf("%w: the document's server answered %d", ErrUnavailable, resp.StatusCode)
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return nil, 0, fmt.Errorf("%w: the document's URL redirects", ErrInvalid)
	default:
		return nil, 0, fmt.Errorf("%w: the document's server answered %d", ErrInvalid, resp.StatusCode)
	}
	mt, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || !isJSONType(mt) {
		return nil, 0, fmt.Errorf("%w: the document is not served as JSON", ErrInvalid)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return nil, 0, fmt.Errorf("%w: the document could not be read", ErrUnavailable)
	}
	if len(body) > maxBodyBytes {
		return nil, 0, fmt.Errorf("%w: the document is larger than %d bytes", ErrInvalid, maxBodyBytes)
	}
	client, err := parseDocument(clientID, body)
	if err != nil {
		return nil, 0, fmt.Errorf("%w: %s", ErrInvalid, err.Error())
	}
	return client, cacheTTL(resp.Header.Values("Cache-Control")), nil
}

// isJSONType: application/json or application/*+json.
func isJSONType(mt string) bool {
	return mt == "application/json" || (strings.HasPrefix(mt, "application/") && strings.HasSuffix(mt, "+json"))
}

// cacheTTL is the document's max-age clamped to [minTTL, maxTTL]; defaultTTL
// when none is given; no-store and no-cache count as the minimum.
func cacheTTL(values []string) time.Duration {
	ttl := defaultTTL
	for _, v := range values {
		for d := range strings.SplitSeq(v, ",") {
			d = strings.ToLower(strings.TrimSpace(d))
			switch {
			case d == "no-store" || d == "no-cache":
				return minTTL
			case strings.HasPrefix(d, "max-age="):
				if n, err := strconv.ParseInt(strings.Trim(strings.TrimPrefix(d, "max-age="), `"`), 10, 64); err == nil && n >= 0 {
					ttl = time.Duration(min(n, int64(maxTTL/time.Second))) * time.Second
				}
			}
		}
	}
	return min(max(ttl, minTTL), maxTTL)
}

type document struct {
	ClientID      string   `json:"client_id"`
	ClientName    string   `json:"client_name"`
	RedirectURIs  []string `json:"redirect_uris"`
	GrantTypes    []string `json:"grant_types"`
	ResponseTypes []string `json:"response_types"`
	AuthMethods   []string `json:"token_endpoint_auth_methods_supported"`
	AuthMethod    *string  `json:"token_endpoint_auth_method"`
}

// parseDocument applies the rules of docs/mcp-auth-spec.md section 4.5.
func parseDocument(clientID string, body []byte) (*Client, error) {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(body, &members); err != nil || members == nil {
		return nil, errors.New("the document is not one JSON object")
	}
	var doc document
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, errors.New("a member of the document has the wrong type")
	}
	_, hasSecret := members["client_secret"]
	_, hasSecretExpiry := members["client_secret_expires_at"]
	_, hasJWKS := members["jwks"]
	_, hasJWKSURI := members["jwks_uri"]
	switch {
	case doc.ClientID != clientID:
		return nil, errors.New("the document's client_id is not the URL it was fetched from")
	case hasSecret || hasSecretExpiry:
		return nil, errors.New("the document carries a client secret")
	case hasJWKS && hasJWKSURI:
		return nil, errors.New("the document has both jwks and jwks_uri")
	}
	name := strings.TrimSpace(doc.ClientName)
	if name == "" || utf8.RuneCountInString(name) > maxNameLength || strings.ContainsFunc(name, func(c rune) bool {
		return unicode.IsControl(c) || unicode.Is(unicode.Cf, c)
	}) {
		return nil, fmt.Errorf("the document's client_name must be 1 to %d characters with no control or formatting characters", maxNameLength)
	}
	if len(doc.RedirectURIs) == 0 || len(doc.RedirectURIs) > maxRedirectURIs {
		return nil, fmt.Errorf("the document must list 1 to %d redirect_uris", maxRedirectURIs)
	}
	for _, ru := range doc.RedirectURIs {
		if err := checkRedirectURI(ru); err != nil {
			return nil, err
		}
	}
	grants := doc.GrantTypes
	if grants == nil {
		grants = []string{"authorization_code"}
	}
	if !slices.Contains(grants, "authorization_code") {
		return nil, errors.New("the document's grant_types must include authorization_code")
	}
	if doc.ResponseTypes != nil && !slices.Contains(doc.ResponseTypes, "code") {
		return nil, errors.New("the document's response_types must include code")
	}
	if doc.AuthMethods != nil && !slices.Contains(doc.AuthMethods, "none") {
		return nil, errors.New("the document's token endpoint authentication must allow none")
	}
	if doc.AuthMethod != nil && *doc.AuthMethod != "none" {
		return nil, errors.New("the document's token_endpoint_auth_method must be none")
	}
	return &Client{
		ClientID:     clientID,
		Name:         name,
		RedirectURIs: slices.Clone(doc.RedirectURIs),
		Refresh:      slices.Contains(grants, "refresh_token"),
	}, nil
}

// checkRedirectURI: https with a host, or http on a loopback host; no
// fragment, no user information, at most maxRedirectLength characters.
func checkRedirectURI(raw string) error {
	if len(raw) > maxRedirectLength {
		return fmt.Errorf("a redirect_uri is longer than %d characters", maxRedirectLength)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.Host == "" || strings.Contains(raw, "#") || u.User != nil {
		return errors.New("a redirect_uri is not an absolute URL without a fragment")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if IsLoopbackHost(u.Hostname()) {
			return nil
		}
	}
	return errors.New("a redirect_uri must be https, or http on 127.0.0.1, [::1] or localhost")
}

// IsLoopbackHost reports a redirect host that names this machine.
func IsLoopbackHost(host string) bool {
	return host == "127.0.0.1" || host == "::1" || strings.EqualFold(host, "localhost")
}

// RedirectAllowed compares a requested redirect_uri with a metadata client's:
// exactly, except that a loopback one matches whatever its port (RFC 8252
// section 7.3).
func RedirectAllowed(requested string, registered []string) bool {
	if slices.Contains(registered, requested) {
		return true
	}
	q, err := url.Parse(requested)
	if err != nil || q.Scheme != "http" || !IsLoopbackHost(q.Hostname()) || q.User != nil || q.Fragment != "" {
		return false
	}
	for _, reg := range registered {
		g, err := url.Parse(reg)
		if err != nil || g.Scheme != "http" || !IsLoopbackHost(g.Hostname()) {
			continue
		}
		if g.Hostname() == q.Hostname() && g.EscapedPath() == q.EscapedPath() && g.RawQuery == q.RawQuery {
			return true
		}
	}
	return false
}
