//go:build integration

package oauthapi

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/clientmetadata"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/grantstore"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

// metadataRig: a client identified by a document served on this machine (the
// loopback allowance), a principal with a role of app_shop, a session cookie.
type metadataRig struct {
	*resourceFixture
	clientID string
	doc      *string
	pk       pkcePair
}

const loopbackRedirect = "http://127.0.0.1:54321/callback"

func newMetadataRig(t *testing.T, enabled bool) *metadataRig {
	t.Helper()
	f := newResourceFixture(t, &auth.OAuthClient{})
	rig := &metadataRig{resourceFixture: f, pk: newPKCE(t)}
	doc := ""
	rig.doc = &doc
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(*rig.doc))
	}))
	t.Cleanup(srv.Close)
	rig.clientID = srv.URL + "/client.json"
	doc = fmt.Sprintf(`{"client_id":%q,"client_name":"Desk Agent","redirect_uris":["http://127.0.0.1/callback"],"grant_types":["authorization_code","refresh_token"],"token_endpoint_auth_method":"none"}`, rig.clientID)

	f.s.OAuthClients = fakeClientFinder{}
	f.s.ClientMetadata = clientmetadata.New(clientmetadata.Config{Enabled: enabled, AllowLoopback: true, PlatformOrigin: resIssuer})
	f.s.Consents = grantstore.NewConsentRepository(testpg.Pool(t))
	f.s.PendingAuth = grantstore.NewPendingAuthRepository(testpg.Pool(t))
	f.s.ValidateSession = func(_ context.Context, tok string, _ bool) (string, time.Time, bool) {
		switch tok {
		case "sess":
			return f.principal, time.Now(), true
		case "other":
			return "prn_someoneelse0", time.Now(), true
		}
		return "", time.Time{}, false
	}
	return rig
}

func (m *metadataRig) authorize(t *testing.T, extra url.Values, session string) *httptest.ResponseRecorder {
	t.Helper()
	q := url.Values{
		"response_type": {"code"}, "client_id": {m.clientID}, "redirect_uri": {loopbackRedirect},
		"state": {"st"}, "scope": {"openid offline_access"}, "code_challenge": {m.pk.challenge}, "code_challenge_method": {"S256"},
		"resource": {resMCP},
	}
	maps.Copy(q, extra)
	req := httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+q.Encode(), nil)
	if session != "" {
		req.AddCookie(&http.Cookie{Name: "fc_session", Value: session})
	}
	rec := httptest.NewRecorder()
	m.s.Authorize(rec, req)
	return rec
}

func location(t *testing.T, rec *httptest.ResponseRecorder) *url.URL {
	t.Helper()
	u, err := url.Parse(rec.Header().Get("Location"))
	require.NoError(t, err)
	return u
}

// consentID starts an authorization and returns the pending consent's id.
func (m *metadataRig) consentID(t *testing.T) string {
	t.Helper()
	rec := m.authorize(t, nil, "sess")
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	loc := location(t, rec)
	require.Equal(t, "/oauth/consent", loc.Path, loc.String())
	id := loc.Query().Get("id")
	require.NotEmpty(t, id)
	return id
}

func (m *metadataRig) answer(t *testing.T, id, decision, origin, session string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/oauth/consent", strings.NewReader(url.Values{"id": {id}, "decision": {decision}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	req.AddCookie(&http.Cookie{Name: "fc_session", Value: session})
	rec := httptest.NewRecorder()
	m.s.ConsentAnswer(rec, req)
	return rec
}

// docs/mcp-auth-spec.md sections 4.5 and 4.6, end to end: authorize, the
// consent page, Allow, the code, the token for the resource, a refresh.
func TestMetadataClient_ConsentToToken(t *testing.T) {
	m := newMetadataRig(t, true)

	// without a resource: refused (a metadata client gets resource tokens only)
	rec := m.authorize(t, url.Values{"resource": nil}, "sess")
	loc := location(t, rec)
	assert.Equal(t, "invalid_target", loc.Query().Get("error"), loc.String())
	assert.Equal(t, "54321", loc.Port(), "a loopback redirect matches on any port")

	// prompt=none: the consent cannot be skipped
	loc = location(t, m.authorize(t, url.Values{"prompt": {"none"}}, "sess"))
	assert.Equal(t, "consent_required", loc.Query().Get("error"), loc.String())

	// no permission at the resource: denied before any page
	loc = location(t, m.authorize(t, url.Values{"resource": {resOther}}, "sess"))
	assert.Equal(t, "access_denied", loc.Query().Get("error"), loc.String())

	// a redirect the document does not list: a 400 page, never a redirect
	rec = m.authorize(t, url.Values{"redirect_uri": {"https://evil.example/cb"}}, "sess")
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Empty(t, rec.Header().Get("Location"))

	// without a session: on to sign in, carrying the resource
	loc = location(t, m.authorize(t, nil, ""))
	assert.Empty(t, loc.Query().Get("error"), loc.String())
	assert.Equal(t, resMCP, loc.Query().Get("resource"))

	// the page
	id := m.consentID(t)
	page := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/oauth/consent?id="+id, nil)
	req.AddCookie(&http.Cookie{Name: "fc_session", Value: "sess"})
	m.s.ConsentPage(page, req)
	require.Equal(t, http.StatusOK, page.Code, page.Body.String())
	body := page.Body.String()
	host := strings.TrimPrefix(strings.TrimSuffix(m.clientID, "/client.json"), "http://")
	assert.Contains(t, body, `<p class="host">`+host+`</p>`)
	assert.Contains(t, body, "Desk Agent")
	assert.Contains(t, body, "the application's own claim")
	assert.Contains(t, body, "<strong>127.0.0.1:54321</strong>")
	assert.Contains(t, body, "runs on this computer")
	assert.Contains(t, body, "<code>shop:order:view</code>")
	assert.Contains(t, body, "<code>shop:order:cancel</code>")
	assert.NotContains(t, body, "platform:admin:everything")
	csp := page.Header().Get("Content-Security-Policy")
	assert.Contains(t, csp, "frame-ancestors 'none'")
	assert.Contains(t, csp, "form-action 'self' http://127.0.0.1:54321")
	assert.Equal(t, "DENY", page.Header().Get("X-Frame-Options"))

	// another person's session sees nothing
	other := httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/oauth/consent?id="+id, nil)
	req.AddCookie(&http.Cookie{Name: "fc_session", Value: "other"})
	m.s.ConsentPage(other, req)
	assert.Equal(t, http.StatusBadRequest, other.Code)
	assert.NotContains(t, other.Body.String(), "Desk Agent")

	// a post from elsewhere, or with no Origin, or by another person, counts for nothing
	assert.Equal(t, http.StatusForbidden, m.answer(t, id, "allow", "", "sess").Code)
	assert.Equal(t, http.StatusForbidden, m.answer(t, id, "allow", "https://evil.example", "sess").Code)
	assert.Equal(t, http.StatusBadRequest, m.answer(t, id, "allow", resIssuer, "other").Code)

	// Allow
	rec = m.answer(t, id, "allow", resIssuer, "sess")
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	loc = location(t, rec)
	assert.Equal(t, "127.0.0.1:54321", loc.Host)
	assert.Equal(t, "st", loc.Query().Get("state"))
	assert.Equal(t, resIssuer, loc.Query().Get("iss"))
	code := loc.Query().Get("code")
	require.NotEmpty(t, code)
	// used once
	assert.Equal(t, http.StatusBadRequest, m.answer(t, id, "allow", resIssuer, "sess").Code)

	// a public client never presents a secret
	rr := doTokenRequest(t, m.s, url.Values{
		"grant_type": {"authorization_code"}, "code": {code},
		"redirect_uri": {loopbackRedirect}, "client_id": {m.clientID}, "client_secret": {"x"}, "code_verifier": {m.pk.verifier},
	})
	assert.Equal(t, "invalid_client", oauthErrorOf(t, rr))

	tokenBody, claims := tokenOf(t, doTokenRequest(t, m.s, url.Values{
		"grant_type": {"authorization_code"}, "code": {code},
		"redirect_uri": {loopbackRedirect}, "client_id": {m.clientID}, "code_verifier": {m.pk.verifier}, "resource": {resMCP},
	}))
	assert.Equal(t, resMCP, claims["aud"])
	assert.Equal(t, m.clientID, claims["azp"])
	assert.Equal(t, "shop:order:view shop:order:cancel", claims["scope"])
	assert.Equal(t, []any{m.shopRole}, claims["roles"])
	refresh, _ := tokenBody["refresh_token"].(string)
	require.NotEmpty(t, refresh, "the document lists refresh_token and offline_access was asked")

	_, claims = tokenOf(t, doTokenRequest(t, m.s, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refresh}, "client_id": {m.clientID},
	}))
	assert.Equal(t, resMCP, claims["aud"])
	assert.Equal(t, "shop:order:view shop:order:cancel", claims["scope"])
}

// A requested scope narrows what the page shows and what the token carries.
func TestMetadataClient_ScopeNarrowsTheConsent(t *testing.T) {
	m := newMetadataRig(t, true)
	rec := m.authorize(t, url.Values{"scope": {"openid shop:order:view platform:admin:everything"}}, "sess")
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	id := location(t, rec).Query().Get("id")
	loc := location(t, m.answer(t, id, "allow", resIssuer, "sess"))
	_, claims := tokenOf(t, doTokenRequest(t, m.s, url.Values{
		"grant_type": {"authorization_code"}, "code": {loc.Query().Get("code")},
		"redirect_uri": {loopbackRedirect}, "client_id": {m.clientID}, "code_verifier": {m.pk.verifier},
	}))
	assert.Equal(t, "shop:order:view", claims["scope"])
}

func TestMetadataClient_Deny(t *testing.T) {
	m := newMetadataRig(t, true)
	loc := location(t, m.answer(t, m.consentID(t), "deny", resIssuer, "sess"))
	assert.Equal(t, "access_denied", loc.Query().Get("error"))
	assert.Equal(t, resIssuer, loc.Query().Get("iss"))
	assert.Empty(t, loc.Query().Get("code"))
}

// Off, or with a document that breaks a rule, the client is unknown: a 400
// page, never a redirect.
func TestMetadataClient_OffOrInvalid(t *testing.T) {
	off := newMetadataRig(t, false)
	rec := off.authorize(t, nil, "sess")
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Empty(t, rec.Header().Get("Location"))

	m := newMetadataRig(t, true)
	*m.doc = fmt.Sprintf(`{"client_id":%q,"client_name":"Desk Agent","redirect_uris":["http://127.0.0.1/callback"],"client_secret":"s"}`, m.clientID)
	rec = m.authorize(t, nil, "sess")
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Empty(t, rec.Header().Get("Location"))
	var body map[string]string
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "invalid_client", body["error"])

	// the discovery documents say what the switch says
	for want, s := range map[bool]*State{false: off.s, true: m.s} {
		d := httptest.NewRecorder()
		s.AuthorizationServerMetadata(d, httptest.NewRequest(http.MethodGet, "/.well-known/oauth-authorization-server", nil))
		var doc map[string]any
		require.NoError(t, json.Unmarshal(d.Body.Bytes(), &doc))
		assert.Equal(t, want, doc["client_id_metadata_document_supported"])
	}
}
