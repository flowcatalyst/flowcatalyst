package oauthapi

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/jwtkeys"
)

// RegisterDiscoveryRoutes mounts the OIDC discovery, the OAuth authorization
// server metadata (RFC 8414) and the JWKS endpoints.
func (s *State) RegisterDiscoveryRoutes(r chi.Router) {
	r.Get("/.well-known/openid-configuration", s.OpenIDConfiguration)
	r.Get("/.well-known/oauth-authorization-server", s.AuthorizationServerMetadata)
	r.Get("/.well-known/jwks.json", s.JWKS)
}

// tokenEndpointAuthMethods are the client authentication methods the token
// endpoint accepts: a confidential client's secret (Basic or in the body), and
// none for a public client, which proves itself with PKCE.
var tokenEndpointAuthMethods = []string{"client_secret_basic", "client_secret_post", "none"}

// grantTypes are the grants /oauth/token serves.
var grantTypes = []string{"authorization_code", "refresh_token", "client_credentials"}

// AuthorizationServerMetadata is the RFC 8414 document
// (docs/mcp-auth-spec.md section 5.1). MCP clients read it first and fall back
// to the OpenID configuration; both describe the same endpoints.
type AuthorizationServerMetadata struct {
	Issuer                                     string   `json:"issuer"`
	AuthorizationEndpoint                      string   `json:"authorization_endpoint"`
	TokenEndpoint                              string   `json:"token_endpoint"`
	JwksURI                                    string   `json:"jwks_uri"`
	RevocationEndpoint                         string   `json:"revocation_endpoint"`
	IntrospectionEndpoint                      string   `json:"introspection_endpoint"`
	UserinfoEndpoint                           string   `json:"userinfo_endpoint"`
	ScopesSupported                            []string `json:"scopes_supported"`
	ResponseTypesSupported                     []string `json:"response_types_supported"`
	ResponseModesSupported                     []string `json:"response_modes_supported"`
	GrantTypesSupported                        []string `json:"grant_types_supported"`
	TokenEndpointAuthMethodsSupported          []string `json:"token_endpoint_auth_methods_supported"`
	CodeChallengeMethodsSupported              []string `json:"code_challenge_methods_supported"`
	AuthorizationResponseIssParameterSupported bool     `json:"authorization_response_iss_parameter_supported"`
	ClientIDMetadataDocumentSupported          bool     `json:"client_id_metadata_document_supported"`
}

// AuthorizationServerMetadata serves GET /.well-known/oauth-authorization-server.
// The issuer has no path, so the RFC 8414 path-insertion forms are not needed.
func (s *State) AuthorizationServerMetadata(w http.ResponseWriter, _ *http.Request) {
	base := s.BaseURL
	w.Header().Set("Cache-Control", "public, max-age=300")
	writeJSON(w, http.StatusOK, AuthorizationServerMetadata{
		Issuer:                            base,
		AuthorizationEndpoint:             base + "/oauth/authorize",
		TokenEndpoint:                     base + "/oauth/token",
		JwksURI:                           base + "/.well-known/jwks.json",
		RevocationEndpoint:                base + "/oauth/revoke",
		IntrospectionEndpoint:             base + "/oauth/introspect",
		UserinfoEndpoint:                  base + "/oauth/userinfo",
		ScopesSupported:                   []string{"openid", "profile", "email", "offline_access"},
		ResponseTypesSupported:            []string{"code"},
		ResponseModesSupported:            []string{"query"},
		GrantTypesSupported:               grantTypes,
		TokenEndpointAuthMethodsSupported: tokenEndpointAuthMethods,
		CodeChallengeMethodsSupported:     []string{"S256"},
		AuthorizationResponseIssParameterSupported: true,
		ClientIDMetadataDocumentSupported:          s.clientMetadataEnabled(),
	})
}

// OIDCDiscoveryDocument is the OIDC discovery document. The advertised
// capabilities are trimmed to what /oauth/authorize actually implements:
// response_types is ["code"] only (no implicit/hybrid) and
// code_challenge_methods is ["S256"] only (no "plain") — earlier documents
// over-advertised both.
type OIDCDiscoveryDocument struct {
	Issuer                           string   `json:"issuer"`
	AuthorizationEndpoint            string   `json:"authorization_endpoint"`
	TokenEndpoint                    string   `json:"token_endpoint"`
	UserinfoEndpoint                 string   `json:"userinfo_endpoint,omitempty"`
	EndSessionEndpoint               string   `json:"end_session_endpoint,omitempty"`
	IntrospectionEndpoint            string   `json:"introspection_endpoint,omitempty"`
	RevocationEndpoint               string   `json:"revocation_endpoint,omitempty"`
	JwksURI                          string   `json:"jwks_uri"`
	ResponseTypesSupported           []string `json:"response_types_supported"`
	SubjectTypesSupported            []string `json:"subject_types_supported"`
	IDTokenSigningAlgValuesSupported []string `json:"id_token_signing_alg_values_supported"`
	// AccessTokenSigningAlgValuesSupported lists the algorithms access tokens
	// can be signed with: RS256, ML-DSA-65 when the keyring holds a key for it
	// (an OAuth client opts in with access_token_signed_response_alg), and
	// EdDSA only when FC_JWT_ACCESS_TOKEN_ALG selects it.
	AccessTokenSigningAlgValuesSupported []string `json:"access_token_signing_alg_values_supported"`
	ScopesSupported                      []string `json:"scopes_supported"`
	TokenEndpointAuthMethodsSupported    []string `json:"token_endpoint_auth_methods_supported"`
	GrantTypesSupported                  []string `json:"grant_types_supported"`
	ClaimsSupported                      []string `json:"claims_supported"`
	CodeChallengeMethodsSupported        []string `json:"code_challenge_methods_supported"`
	RequestParameterSupported            bool     `json:"request_parameter_supported"`
	RequestURIParameterSupported         bool     `json:"request_uri_parameter_supported"`
	// AuthorizationResponseIssParameterSupported: every authorization response
	// carries iss (RFC 9207).
	AuthorizationResponseIssParameterSupported bool `json:"authorization_response_iss_parameter_supported"`
	// ClientIDMetadataDocumentSupported: a client_id may be the URL of a Client
	// ID Metadata Document (docs/mcp-auth-spec.md section 4).
	ClientIDMetadataDocumentSupported bool `json:"client_id_metadata_document_supported"`
}

// OpenIDConfiguration serves GET /.well-known/openid-configuration.
func (s *State) OpenIDConfiguration(w http.ResponseWriter, _ *http.Request) {
	base := s.BaseURL
	writeJSON(w, http.StatusOK, OIDCDiscoveryDocument{
		Issuer:                 base,
		AuthorizationEndpoint:  base + "/oauth/authorize",
		TokenEndpoint:          base + "/oauth/token",
		UserinfoEndpoint:       base + "/oauth/userinfo",
		EndSessionEndpoint:     base + "/auth/oidc/session/end",
		IntrospectionEndpoint:  base + "/oauth/introspect",
		RevocationEndpoint:     base + "/oauth/revoke",
		JwksURI:                base + "/.well-known/jwks.json",
		ResponseTypesSupported: []string{"code"},
		SubjectTypesSupported:  []string{"public"},
		// Report the algorithms actually in use, not a hardcoded RS256. The
		// service runs HS256 when no RSA key material is configured (the dev
		// default), and a relying party that trusts this document would then
		// try to verify RS256 signatures against an empty JWKS. ML-DSA-65
		// (post-quantum) is listed when its key is configured; a client opts
		// in with id_token_signed_response_alg, RS256 stays the default.
		IDTokenSigningAlgValuesSupported:     s.Auth.IDTokenSigningAlgs(),
		AccessTokenSigningAlgValuesSupported: s.Auth.AccessTokenSigningAlgs(),
		ScopesSupported:                      []string{"openid", "profile", "email", "offline_access"},
		TokenEndpointAuthMethodsSupported:    tokenEndpointAuthMethods,
		GrantTypesSupported:                  grantTypes,
		ClaimsSupported: []string{
			"sub", "iss", "aud", "exp", "iat", "auth_time", "nonce",
			"name", "email", "email_verified", "acr", "amr", "azp",
			"type", "scope", "client_id", "roles", "applications", "clients",
		},
		CodeChallengeMethodsSupported: []string{"S256"},
		RequestParameterSupported:     false,
		RequestURIParameterSupported:  false,

		AuthorizationResponseIssParameterSupported: true,
		ClientIDMetadataDocumentSupported:          s.clientMetadataEnabled(),
	})
}

// JWK is one JSON Web Key: RSA (n, e), Ed25519 (kty OKP, crv, x) or ML-DSA
// (kty AKP, pub — RFC 9964).
type JWK = jwtkeys.JWK

type JWKSResponse struct {
	Keys []JWK `json:"keys"`
}

// JWKS serves GET /.well-known/jwks.json: every published key (current,
// pending a rotation, and retired) from authservice.
func (s *State) JWKS(w http.ResponseWriter, _ *http.Request) {
	keys := s.Auth.AllJWKSKeys()
	if keys == nil {
		keys = []JWK{}
	}
	writeJSON(w, http.StatusOK, JWKSResponse{Keys: keys})
}
