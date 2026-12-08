//go:build integration

package oauthapi

import (
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/lestrrat-go/jwx/v4/jwk"
	"github.com/lestrrat-go/jwx/v4/jwt"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/grantstore"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

func jwtHeader(t *testing.T, tok string) map[string]any {
	t.Helper()
	seg, _, _ := strings.Cut(tok, ".")
	b, err := base64.RawURLEncoding.DecodeString(seg)
	require.NoError(t, err)
	var h map[string]any
	require.NoError(t, json.Unmarshal(b, &h))
	return h
}

// accessAlgState is a State over RS256 + ML-DSA-65 keys with the real
// principal, grant and encryption stores behind it.
func accessAlgState(t *testing.T, withMLDSA bool) *State {
	t.Helper()
	s := stateForLoginAttemptIPUA(t)
	pool := testpg.Pool(t)
	if withMLDSA {
		s.Auth = mldsaState(t).Auth
	} else {
		s.Auth = testState(t).Auth
	}
	s.AuthCodes = grantstore.NewAuthorizationCodeRepository(pool)
	s.RefreshTokens = grantstore.NewRefreshTokenRepository(pool)
	s.BaseURL = "https://fc.example"
	return s
}

func servedJWKS(t *testing.T, s *State) jwk.Set {
	t.Helper()
	rec := httptest.NewRecorder()
	s.JWKS(rec, httptest.NewRequest("GET", "/.well-known/jwks.json", nil))
	set, err := jwk.Parse(rec.Body.Bytes())
	require.NoError(t, err)
	return set
}

// verifyIndependently checks a token with jwx against the served JWKS (an
// implementation that is not ours) and returns its audience-checked header.
func verifyIndependently(t *testing.T, s *State, tok, aud string) map[string]any {
	t.Helper()
	_, err := jwt.ParseString(tok, jwt.WithKeySet(servedJWKS(t, s)), jwt.WithIssuer("https://fc.example"), jwt.WithAudience(aud))
	require.NoError(t, err, "jwx refused the token")
	return jwtHeader(t, tok)
}

func ccToken(t *testing.T, s *State, c *auth.OAuthClient) (int, map[string]any) {
	t.Helper()
	s.OAuthClients = fakeClientFinder{client: c}
	rr := doTokenRequest(t, s, url.Values{
		"grant_type": {"client_credentials"}, "client_id": {c.ClientID}, "client_secret": {"s3cr3t"},
	})
	var body map[string]any
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &body))
	return rr.Code, body
}

func TestClientCredentialsAccessTokenFollowsClientAlg(t *testing.T) {
	s := accessAlgState(t, true)
	pid := newActivePrincipal(t, "cc-access-alg@token.test")
	ml, ok := s.Auth.Keys().Signing("ML-DSA-65")
	require.True(t, ok)
	rs, ok := s.Auth.Keys().Signing("RS256")
	require.True(t, ok)

	for _, tc := range []struct {
		name, setting, wantAlg, wantKID string
	}{
		{"ML-DSA-65", auth.AccessTokenAlgMLDSA65, "ML-DSA-65", ml.KID},
		{"RS256", auth.AccessTokenAlgRS256, "RS256", rs.KID},
		{"NULL is the platform default", "", "RS256", rs.KID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := confidentialClient(t, s, "oac_ccalg_"+strings.ToLower(strings.ReplaceAll(tc.name, " ", "_")), pid, "s3cr3t")
			c.AccessTokenSignedResponseAlg = tc.setting
			code, body := ccToken(t, s, c)
			require.Equal(t, 200, code, body)
			tok, _ := body["access_token"].(string)
			h := verifyIndependently(t, s, tok, "https://fc.example")
			assert.Equal(t, tc.wantAlg, h["alg"])
			assert.Equal(t, tc.wantKID, h["kid"])
		})
	}

	t.Run("a developer credential has no client and takes the platform default", func(t *testing.T) {
		// mintClientCredentialsToken with a nil client is the developer path.
		p, err := s.Principals.FindByID(t.Context(), ids.PrincipalID(pid))
		require.NoError(t, err)
		tok, err := s.Auth.GenerateAccessTokenWithScopeAlg(p, nil, accessTokenAlgOf(nil))
		require.NoError(t, err)
		assert.Equal(t, "RS256", jwtHeader(t, tok)["alg"])
	})
}

func TestClientCredentialsFailsClosedWithoutMLDSAKey(t *testing.T) {
	s := accessAlgState(t, false) // RS256 only
	pid := newActivePrincipal(t, "cc-access-closed@token.test")
	c := confidentialClient(t, s, "oac_ccalg_closed", pid, "s3cr3t")
	c.AccessTokenSignedResponseAlg = auth.AccessTokenAlgMLDSA65
	code, body := ccToken(t, s, c)
	assert.Equal(t, 500, code)
	assert.Equal(t, "server_error", body["error"], "the same class the ID-token path answers with")
	assert.Nil(t, body["access_token"], "nothing is signed RS256 instead")
}

// authorization_code and refresh, in both token_use variants (identity and
// api), follow the client's setting; the ID token follows its own.
func TestInteractiveAccessTokenFollowsClientAlg(t *testing.T) {
	s := accessAlgState(t, true)
	pid := newActivePrincipal(t, "ac-access-alg@token.test")
	ml, _ := s.Auth.Keys().Signing("ML-DSA-65")
	redirect := "https://acalg.test/cb"

	for _, tc := range []struct {
		name         string
		apiAccess    bool
		accessAlg    string
		idAlg        string
		wantAccess   string
		wantID       string
		wantTokenUse string
	}{
		{"identity ML-DSA access, default ID", false, auth.AccessTokenAlgMLDSA65, "", "ML-DSA-65", "RS256", "identity"},
		{"api ML-DSA access, default ID", true, auth.AccessTokenAlgMLDSA65, "", "ML-DSA-65", "RS256", "api"},
		{"api default access, ML-DSA ID", true, "", auth.IDTokenAlgMLDSA65, "RS256", "ML-DSA-65", "api"},
		{"identity both ML-DSA", false, auth.AccessTokenAlgMLDSA65, auth.IDTokenAlgMLDSA65, "ML-DSA-65", "ML-DSA-65", "identity"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clientID := "acalg-" + strings.ReplaceAll(strings.ToLower(tc.name), " ", "-")
			c := &auth.OAuthClient{
				ClientID: clientID, Active: true, APIAccess: tc.apiAccess,
				RedirectURIs: []string{redirect}, GrantTypes: []string{"authorization_code", "refresh_token"},
				AccessTokenSignedResponseAlg: tc.accessAlg, IDTokenSignedResponseAlg: tc.idAlg,
			}
			s.OAuthClients = fakeClientFinder{client: c}
			scope := "openid offline_access"
			raw := clientID + "-code-xxxxxxxxxxxxxxxxxxxx"
			code := grantstore.NewAuthorizationCode(raw, ids.OAuthClientID(clientID), pid, redirect)
			code.Scope = &scope
			require.NoError(t, s.AuthCodes.Insert(t.Context(), code))

			rr := doTokenRequest(t, s, url.Values{
				"grant_type": {"authorization_code"}, "code": {raw}, "redirect_uri": {redirect}, "client_id": {clientID},
			})
			require.Equal(t, 200, rr.Code, rr.Body.String())
			var resp struct {
				AccessToken  string  `json:"access_token"`
				IDToken      string  `json:"id_token"`
				RefreshToken *string `json:"refresh_token"`
			}
			require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
			h := verifyIndependently(t, s, resp.AccessToken, "https://fc.example")
			assert.Equal(t, tc.wantAccess, h["alg"])
			if tc.wantAccess == "ML-DSA-65" {
				assert.Equal(t, ml.KID, h["kid"])
			}
			assert.Equal(t, tc.wantTokenUse, decodeClaims(t, resp.AccessToken)["token_use"])
			assert.Equal(t, tc.wantID, verifyIndependently(t, s, resp.IDToken, clientID)["alg"])

			// Refresh keeps the client's algorithm.
			require.NotNil(t, resp.RefreshToken)
			rr = doTokenRequest(t, s, url.Values{
				"grant_type": {"refresh_token"}, "refresh_token": {*resp.RefreshToken}, "client_id": {clientID},
			})
			require.Equal(t, 200, rr.Code, rr.Body.String())
			var refreshed struct {
				AccessToken string `json:"access_token"`
			}
			require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &refreshed))
			assert.Equal(t, tc.wantAccess, verifyIndependently(t, s, refreshed.AccessToken, "https://fc.example")["alg"])
		})
	}
}

func TestInteractiveAccessTokenFailsClosedWithoutMLDSAKey(t *testing.T) {
	s := accessAlgState(t, false)
	pid := newActivePrincipal(t, "ac-access-closed@token.test")
	redirect := "https://acclosed.test/cb"
	c := &auth.OAuthClient{
		ClientID: "acclosed", Active: true, RedirectURIs: []string{redirect},
		GrantTypes: []string{"authorization_code"}, AccessTokenSignedResponseAlg: auth.AccessTokenAlgMLDSA65,
	}
	s.OAuthClients = fakeClientFinder{client: c}
	scope := "openid"
	code := grantstore.NewAuthorizationCode("acclosed-code-xxxxxxxxxxxxxxxxxxxx", "acclosed", pid, redirect)
	code.Scope = &scope
	require.NoError(t, s.AuthCodes.Insert(t.Context(), code))
	rr := doTokenRequest(t, s, url.Values{
		"grant_type": {"authorization_code"}, "code": {"acclosed-code-xxxxxxxxxxxxxxxxxxxx"}, "redirect_uri": {redirect}, "client_id": {"acclosed"},
	})
	assert.Equal(t, 500, rr.Code)
	assert.Contains(t, rr.Body.String(), "server_error")
	assert.NotContains(t, rr.Body.String(), "access_token")
}
