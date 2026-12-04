package oauthapi

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"testing"
)

// The RFC 8414 document an MCP client reads first (docs/mcp-auth-spec.md
// section 5.1): the issuer, the endpoints, PKCE with S256 only, iss on the
// authorization response, and no registration endpoint.
func TestAuthorizationServerMetadata(t *testing.T) {
	s := testState(t)
	rec := httptest.NewRecorder()
	s.AuthorizationServerMetadata(rec, httptest.NewRequest("GET", "/.well-known/oauth-authorization-server", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=300" {
		t.Errorf("Cache-Control = %q", got)
	}
	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for k, want := range map[string]string{
		"issuer":                 "https://fc.example",
		"authorization_endpoint": "https://fc.example/oauth/authorize",
		"token_endpoint":         "https://fc.example/oauth/token",
		"jwks_uri":               "https://fc.example/.well-known/jwks.json",
		"revocation_endpoint":    "https://fc.example/oauth/revoke",
		"introspection_endpoint": "https://fc.example/oauth/introspect",
	} {
		if doc[k] != want {
			t.Errorf("%s = %v, want %s", k, doc[k], want)
		}
	}
	assertContains(t, doc, "code_challenge_methods_supported", "S256")
	assertNotContains(t, doc, "code_challenge_methods_supported", "plain")
	assertContains(t, doc, "response_types_supported", "code")
	assertContains(t, doc, "token_endpoint_auth_methods_supported", "none")
	assertContains(t, doc, "grant_types_supported", "client_credentials")
	if doc["authorization_response_iss_parameter_supported"] != true {
		t.Errorf("authorization_response_iss_parameter_supported = %v", doc["authorization_response_iss_parameter_supported"])
	}
	if doc["client_id_metadata_document_supported"] != false {
		t.Errorf("client_id_metadata_document_supported = %v, want false while the switch is off", doc["client_id_metadata_document_supported"])
	}
	if _, has := doc["registration_endpoint"]; has {
		t.Error("no dynamic client registration is offered")
	}
}

// The OpenID configuration says the same about iss and public clients.
func TestOpenIDConfigurationIssAndPublicClients(t *testing.T) {
	s := testState(t)
	rec := httptest.NewRecorder()
	s.OpenIDConfiguration(rec, httptest.NewRequest("GET", "/.well-known/openid-configuration", nil))
	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if doc["authorization_response_iss_parameter_supported"] != true {
		t.Errorf("authorization_response_iss_parameter_supported = %v", doc["authorization_response_iss_parameter_supported"])
	}
	assertContains(t, doc, "token_endpoint_auth_methods_supported", "none")
}

// Every redirect back to the client carries iss (RFC 9207), an error as well
// as a code.
func TestAuthorizeErrorRedirectCarriesIss(t *testing.T) {
	s := &State{OAuthClients: fakeClientFinder{client: activeClient("https://app/cb")}, BaseURL: "https://fc.example"}
	rec := httptest.NewRecorder()
	s.Authorize(rec, httptest.NewRequest("GET", "/oauth/authorize?response_type=token&client_id=c&redirect_uri=https://app/cb&state=xyz", nil))
	if rec.Code != 307 {
		t.Fatalf("status = %d, want 307", rec.Code)
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if got := loc.Query().Get("iss"); got != "https://fc.example" {
		t.Errorf("iss = %q in %s", got, loc)
	}
	if got := loc.Query().Get("error"); got != "unsupported_response_type" {
		t.Errorf("error = %q", got)
	}
}

// A refusal before the redirect_uri is validated is no redirect, so it has no
// iss to carry: the guard against an open redirect stays.
func TestAuthorizeUnknownClientIsNoRedirect(t *testing.T) {
	s := &State{OAuthClients: fakeClientFinder{}, BaseURL: "https://fc.example"}
	rec := httptest.NewRecorder()
	s.Authorize(rec, httptest.NewRequest("GET", "/oauth/authorize?response_type=code&client_id=x&redirect_uri=https://evil/cb&state=s", nil))
	if rec.Code != 400 || rec.Header().Get("Location") != "" {
		t.Fatalf("status %d, Location %q; want a 400 without a redirect", rec.Code, rec.Header().Get("Location"))
	}
}
