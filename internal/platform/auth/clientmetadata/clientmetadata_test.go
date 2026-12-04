package clientmetadata

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/netguard"
)

func TestValidateClientID(t *testing.T) {
	strict := New(Config{Enabled: true, PlatformOrigin: "https://fc.example"})
	for _, ok := range []string{
		"https://claude.ai/oauth/mcp-oauth-client-metadata",
		"https://app.example.com/client.json",
		"https://app.example.com:8443/c",
	} {
		assert.NoError(t, strict.ValidateClientID(ok), ok)
	}
	for _, bad := range []string{
		"http://app.example.com/client.json",
		"https://app.example.com",
		"https://app.example.com/",
		"https://app.example.com/a/../b",
		"https://app.example.com/a/%2e%2e/b",
		"https://app.example.com/./b",
		"https://app.example.com/c?x=1",
		"https://app.example.com/c?",
		"https://app.example.com/c#f",
		"https://user@app.example.com/c",
		"https://localhost/c",
		"https://127.0.0.1/c",
		"https://10.0.0.1/c",
		"https://169.254.169.254/latest",
		"https://[::1]/c",
		"https://fc.example/client.json",
		"https://FC.example:443/client.json",
		"https://app.example.com/a b",
		"ftp://app.example.com/c",
		"https://app.example.com/" + strings.Repeat("a", MaxClientIDLength),
	} {
		assert.Error(t, strict.ValidateClientID(bad), bad)
	}

	hosts := New(Config{Enabled: true, Hosts: []string{"claude.ai", "*.example.com"}})
	assert.NoError(t, hosts.ValidateClientID("https://claude.ai/c"))
	assert.NoError(t, hosts.ValidateClientID("https://app.example.com/c"))
	assert.Error(t, hosts.ValidateClientID("https://example.com/c"))
	assert.Error(t, hosts.ValidateClientID("https://a.b.example.com/c"))
	assert.Error(t, hosts.ValidateClientID("https://evil.test/c"))

	loop := New(Config{Enabled: true, AllowLoopback: true})
	assert.NoError(t, loop.ValidateClientID("http://127.0.0.1:8080/c"))
	assert.NoError(t, loop.ValidateClientID("http://localhost:8080/c"))
	assert.Error(t, loop.ValidateClientID("http://app.example.com/c"), "http only on loopback")
	assert.Error(t, loop.ValidateClientID("https://10.0.0.1/c"), "private stays refused")
}

func TestIsCandidate(t *testing.T) {
	assert.False(t, (*Resolver)(nil).IsCandidate("https://a.example/c"))
	assert.False(t, New(Config{}).IsCandidate("https://a.example/c"), "off")
	on := New(Config{Enabled: true})
	assert.True(t, on.IsCandidate("https://a.example/c"))
	assert.False(t, on.IsCandidate("http://127.0.0.1/c"))
	assert.False(t, on.IsCandidate("oac_123"))
	assert.True(t, New(Config{Enabled: true, AllowLoopback: true}).IsCandidate("http://127.0.0.1/c"))
}

// docServer serves documents at /{name}; handler may be swapped per test.
type docServer struct {
	*httptest.Server
	mu      sync.Mutex
	handler http.HandlerFunc
	hits    atomic.Int32
}

func newDocServer(t *testing.T) *docServer {
	t.Helper()
	d := &docServer{}
	d.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.hits.Add(1)
		d.mu.Lock()
		h := d.handler
		d.mu.Unlock()
		h(w, r)
	}))
	t.Cleanup(d.Close)
	return d
}

func (d *docServer) serve(h http.HandlerFunc) {
	d.mu.Lock()
	d.handler = h
	d.mu.Unlock()
}

func jsonDoc(body string, headers ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		for i := 0; i+1 < len(headers); i += 2 {
			w.Header().Set(headers[i], headers[i+1])
		}
		_, _ = w.Write([]byte(body))
	}
}

func validDoc(id string, extra string) string {
	return fmt.Sprintf(`{"client_id":%q,"client_name":"Agent","redirect_uris":["http://127.0.0.1/callback","https://agent.example/cb"],"grant_types":["authorization_code","refresh_token"]%s}`, id, extra)
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func loopResolver(c *clock) *Resolver {
	return New(Config{Enabled: true, AllowLoopback: true}, WithClock(c.now))
}

func TestResolveAndCache(t *testing.T) {
	d := newDocServer(t)
	id := d.URL + "/client.json"
	d.serve(jsonDoc(validDoc(id, ""), "Cache-Control", "max-age=60"))
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	r := loopResolver(c)

	got, err := r.Resolve(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, &Client{ClientID: id, Name: "Agent", RedirectURIs: []string{"http://127.0.0.1/callback", "https://agent.example/cb"}, Refresh: true}, got)

	// max-age 60 is clamped up to five minutes
	c.add(4 * time.Minute)
	_, err = r.Resolve(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, int32(1), d.hits.Load())
	c.add(2 * time.Minute)
	_, err = r.Resolve(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, int32(2), d.hits.Load())

	// a transient failure keeps the document held; within the pause no fetch
	d.serve(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
	c.add(6 * time.Minute)
	got, err = r.Resolve(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, "Agent", got.Name)
	_, err = r.Resolve(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, int32(3), d.hits.Load(), "paused after the failure")

	// once the document is gone (404) the client is invalid, and stays so
	d.serve(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })
	c.add(31 * time.Second)
	_, err = r.Resolve(t.Context(), id)
	assert.ErrorIs(t, err, ErrInvalid)
	d.serve(jsonDoc(validDoc(id, "")))
	_, err = r.Resolve(t.Context(), id)
	assert.ErrorIs(t, err, ErrInvalid, "the pause answers what the failure was")
	c.add(31 * time.Second)
	_, err = r.Resolve(t.Context(), id)
	assert.NoError(t, err)
}

func TestUnavailableWithoutACachedDocument(t *testing.T) {
	d := newDocServer(t)
	id := d.URL + "/c"
	d.serve(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	_, err := loopResolver(&clock{t: time.Now()}).Resolve(t.Context(), id)
	assert.ErrorIs(t, err, ErrUnavailable)
}

func TestDocumentRules(t *testing.T) {
	d := newDocServer(t)
	for name, tc := range map[string]struct {
		h    func(id string) http.HandlerFunc
		want error
	}{
		"another client_id": {func(id string) http.HandlerFunc { return jsonDoc(validDoc(id+"x", "")) }, ErrInvalid},
		"a secret":          {func(id string) http.HandlerFunc { return jsonDoc(validDoc(id, `,"client_secret":"s"`)) }, ErrInvalid},
		"a secret expiry":   {func(id string) http.HandlerFunc { return jsonDoc(validDoc(id, `,"client_secret_expires_at":0`)) }, ErrInvalid},
		"jwks and jwks_uri": {func(id string) http.HandlerFunc { return jsonDoc(validDoc(id, `,"jwks":{},"jwks_uri":"https://a/j"`)) }, ErrInvalid},
		"a secret method": {func(id string) http.HandlerFunc {
			return jsonDoc(validDoc(id, `,"token_endpoint_auth_method":"client_secret_basic"`))
		}, ErrInvalid},
		"methods without none": {func(id string) http.HandlerFunc {
			return jsonDoc(validDoc(id, `,"token_endpoint_auth_methods_supported":["private_key_jwt"]`))
		}, ErrInvalid},
		"no code grant": {func(id string) http.HandlerFunc {
			return jsonDoc(fmt.Sprintf(`{"client_id":%q,"client_name":"A","redirect_uris":["https://a/cb"],"grant_types":["client_credentials"]}`, id))
		}, ErrInvalid},
		"no code response": {func(id string) http.HandlerFunc { return jsonDoc(validDoc(id, `,"response_types":["token"]`)) }, ErrInvalid},
		"no name": {func(id string) http.HandlerFunc {
			return jsonDoc(fmt.Sprintf(`{"client_id":%q,"client_name":"  ","redirect_uris":["https://a/cb"]}`, id))
		}, ErrInvalid},
		"a name that reverses text": {func(id string) http.HandlerFunc {
			return jsonDoc(fmt.Sprintf(`{"client_id":%q,"client_name":%q,"redirect_uris":["https://a/cb"]}`, id, "Agent\u202egnp.exe"))
		}, ErrInvalid},
		"no redirect_uris": {func(id string) http.HandlerFunc {
			return jsonDoc(fmt.Sprintf(`{"client_id":%q,"client_name":"A","redirect_uris":[]}`, id))
		}, ErrInvalid},
		"an http redirect": {func(id string) http.HandlerFunc {
			return jsonDoc(fmt.Sprintf(`{"client_id":%q,"client_name":"A","redirect_uris":["http://agent.example/cb"]}`, id))
		}, ErrInvalid},
		"a redirect with a fragment": {func(id string) http.HandlerFunc {
			return jsonDoc(fmt.Sprintf(`{"client_id":%q,"client_name":"A","redirect_uris":["https://a/cb#x"]}`, id))
		}, ErrInvalid},
		"a name of the wrong type": {func(id string) http.HandlerFunc {
			return jsonDoc(fmt.Sprintf(`{"client_id":%q,"client_name":7,"redirect_uris":["https://a/cb"]}`, id))
		}, ErrInvalid},
		"not an object": {func(string) http.HandlerFunc { return jsonDoc(`[1]`) }, ErrInvalid},
		"two objects":   {func(id string) http.HandlerFunc { return jsonDoc(validDoc(id, "") + validDoc(id, "")) }, ErrInvalid},
		"too large": {func(id string) http.HandlerFunc {
			return jsonDoc(validDoc(id, `,"x":"`+strings.Repeat("a", maxBodyBytes)+`"`))
		}, ErrInvalid},
		"not JSON": {func(id string) http.HandlerFunc { return jsonDoc(validDoc(id, ""), "Content-Type", "text/html") }, ErrInvalid},
		"a redirect": {func(string) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/elsewhere", http.StatusFound) }
		}, ErrInvalid},
		"a server error": {func(string) http.HandlerFunc {
			return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }
		}, ErrUnavailable},
		"+json": {func(id string) http.HandlerFunc {
			return jsonDoc(validDoc(id, ""), "Content-Type", "application/oauth-client+json; charset=utf-8")
		}, nil},
		"unknown members ignored": {func(id string) http.HandlerFunc {
			return jsonDoc(validDoc(id, `,"logo_uri":"https://evil/x.png","scope":"everything"`))
		}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			id := d.URL + "/" + strings.ReplaceAll(name, " ", "-")
			d.serve(tc.h(id))
			_, err := loopResolver(&clock{t: time.Now()}).Resolve(t.Context(), id)
			if tc.want == nil {
				assert.NoError(t, err)
			} else {
				assert.ErrorIs(t, err, tc.want)
			}
		})
	}
}

// One fetch per URL however many requests wait for it.
func TestConcurrentRequestsShareOneFetch(t *testing.T) {
	d := newDocServer(t)
	id := d.URL + "/c"
	release := make(chan struct{})
	d.serve(func(w http.ResponseWriter, r *http.Request) {
		<-release
		jsonDoc(validDoc(id, ""))(w, r)
	})
	r := loopResolver(&clock{t: time.Now()})
	var wg sync.WaitGroup
	errs := make(chan error, 5)
	for range 5 {
		wg.Go(func() {
			_, err := r.Resolve(context.Background(), id)
			errs <- err
		})
	}
	time.Sleep(100 * time.Millisecond)
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		assert.NoError(t, err)
	}
	assert.Equal(t, int32(1), d.hits.Load())
}

// With every fetch slot taken, a new URL is unavailable at once.
func TestConcurrencyLimit(t *testing.T) {
	r := loopResolver(&clock{t: time.Now()})
	for range maxConcurrent {
		r.sem <- struct{}{}
	}
	_, err := r.Resolve(t.Context(), "http://127.0.0.1:1/c")
	assert.ErrorIs(t, err, ErrUnavailable)
}

// The dial is guarded after DNS: without the loopback allowance a
// connection to this machine is refused whatever the name said.
func TestTheDialIsGuarded(t *testing.T) {
	d := newDocServer(t)
	strict := New(Config{Enabled: true})
	tr := strict.client.Transport.(*http.Transport) //nolint:forcetypeassert // built by New
	_, port, _ := net.SplitHostPort(d.Listener.Addr().String())
	_, err := tr.DialContext(t.Context(), "tcp", net.JoinHostPort("localhost", port))
	assert.True(t, errors.Is(err, netguard.ErrBlocked), "err = %v", err)
	assert.Nil(t, tr.Proxy, "no proxy from the environment")
}

func TestCacheTTL(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"":                       defaultTTL,
		"max-age=60":             minTTL,
		"public, max-age=3600":   time.Hour,
		"max-age=999999999":      maxTTL,
		"no-store":               minTTL,
		"max-age=3600, no-cache": minTTL,
		"max-age=x":              defaultTTL,
	} {
		assert.Equal(t, want, cacheTTL([]string{in}), in)
	}
}

func TestRedirectAllowed(t *testing.T) {
	reg := []string{"http://127.0.0.1/callback", "https://agent.example/cb", "http://localhost:3000/cb"}
	for uri, want := range map[string]bool{
		"https://agent.example/cb":          true,
		"https://agent.example/cb/":         false,
		"https://AGENT.example/cb":          false,
		"http://127.0.0.1/callback":         true,
		"http://127.0.0.1:53682/callback":   true,
		"http://127.0.0.1:53682/other":      false,
		"http://[::1]:53682/callback":       false,
		"http://localhost:4000/cb":          true,
		"http://127.0.0.1:53682/callback?x": false,
	} {
		assert.Equal(t, want, RedirectAllowed(uri, reg), uri)
	}
}
