//go:build integration

package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/accesstokenstore"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatch"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal"
	principalops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal/operations"
	roledomain "github.com/flowcatalyst/flowcatalyst-go/internal/platform/role"
	roleops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/role/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/seed"
	platformmw "github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/middleware"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

func TestFcdevOpaqueBearerEndToEndWithAuthCache(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pool := testpg.Pool(t)
	require.NoError(t, seed.NewSeeder(pool).SeedFcdevCLIClient(ctx))

	t.Setenv("FC_JWT_KEY_STORE", KeyStoreConfig)
	keyPath := filepath.Join(t.TempDir(), "signing.pem")
	cfg := EnvCfg{
		JWTIssuer:           xoPublicBase,
		JWTSigningKeyPath:   keyPath,
		SessionTTLSecs:      3600,
		AccessTokenTTLSecs:  3600,
		RefreshTokenTTLSecs: 3600,
		AuthCacheTTLSecs:    30,
	}
	r := chi.NewRouter()
	handles, err := WirePlatform(r, pool, cfg, dispatch.Settings{})
	require.NoError(t, err)
	require.NotNil(t, handles.SigningKeys, "AuthCacheTTLSecs > 0 must wire the authcache LISTEN background runner")
	handles.SigningKeys(ctx)
	authProvider := handles.PushAuth.Provider
	require.NotNil(t, authProvider.AuthCache())
	select {
	case <-authProvider.AuthCache().Listening():
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for authcache LISTEN")
	}

	principals := principal.NewRepository(pool)
	roles := roledomain.NewRepository(pool)
	uow := testpg.NewUoW(t)

	appCode := "op" + strings.ToLower(string(ids.NewPrincipalID())[4:10])
	testpg.EnsureApplication(t, appCode)
	permRead := appCode + ":doc:item:read"
	permWrite := appCode + ":doc:item:write"
	permAdmin := appCode + ":doc:item:admin"

	roleReadEv, err := usecaseop.Run(testpg.AnchorCtx(), uow, roleops.CreateRole(roles),
		roleops.CreateCommand{ApplicationCode: appCode, RoleName: "reader", DisplayName: "Reader", Permissions: []string{permRead}}, testpg.TestEC())
	require.NoError(t, err)
	roleWriteEv, err := usecaseop.Run(testpg.AnchorCtx(), uow, roleops.CreateRole(roles),
		roleops.CreateCommand{ApplicationCode: appCode, RoleName: "writer", DisplayName: "Writer", Permissions: []string{permWrite}}, testpg.TestEC())
	require.NoError(t, err)

	userEv, err := usecaseop.Run(testpg.AnchorCtx(), uow, principalops.CreateUser(principals),
		principalops.CreateCommand{Email: appCode + "@opaque.example.com", Name: new("Opaque Dev"), Scope: "ANCHOR"}, testpg.TestEC())
	require.NoError(t, err)
	_, err = usecaseop.Run(testpg.AnchorCtx(), uow, principalops.AssignRoles(principals, roles),
		principalops.AssignRolesCommand{UserID: userEv.UserID, Roles: []string{roleReadEv.Name, roleWriteEv.Name}}, testpg.TestEC())
	require.NoError(t, err)

	sessionCookie, err := authProvider.MintSessionToken(ctx, string(userEv.UserID), time.Hour)
	require.NoError(t, err)
	cookieName := platformmw.SessionCookieName
	if platformmw.SessionCookiesSecure() {
		cookieName = platformmw.HostSessionCookieName
	}

	doLogin := func(scope string) (accessTok, refreshTok, idTok string) {
		t.Helper()
		b := make([]byte, 32)
		_, err := rand.Read(b)
		require.NoError(t, err)
		verifier := base64.RawURLEncoding.EncodeToString(b)
		sum := sha256.Sum256([]byte(verifier))
		challenge := base64.RawURLEncoding.EncodeToString(sum[:])

		redirectURI := "http://127.0.0.1:53682/callback"
		q := url.Values{
			"response_type":         {"code"},
			"client_id":             {auth.FcdevCLIClientID},
			"redirect_uri":          {redirectURI},
			"state":                 {"st1"},
			"scope":                 {scope},
			"code_challenge":        {challenge},
			"code_challenge_method": {"S256"},
		}
		authReq := httptest.NewRequest(http.MethodGet, xoPublicBase+"/oauth/authorize?"+q.Encode(), nil)
		authReq.AddCookie(&http.Cookie{Name: cookieName, Value: sessionCookie})
		authRec := httptest.NewRecorder()
		r.ServeHTTP(authRec, authReq)
		require.Equal(t, http.StatusTemporaryRedirect, authRec.Code, authRec.Body.String())
		loc, err := url.Parse(authRec.Header().Get("Location"))
		require.NoError(t, err)
		code := loc.Query().Get("code")
		require.NotEmpty(t, code, "authorize redirected to %s", authRec.Header().Get("Location"))

		form := url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {code},
			"redirect_uri":  {redirectURI},
			"client_id":     {auth.FcdevCLIClientID},
			"code_verifier": {verifier},
		}
		tokReq := httptest.NewRequest(http.MethodPost, xoPublicBase+"/oauth/token", strings.NewReader(form.Encode()))
		tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		tokRec := httptest.NewRecorder()
		r.ServeHTTP(tokRec, tokReq)
		require.Equal(t, http.StatusOK, tokRec.Code, tokRec.Body.String())
		var body map[string]any
		require.NoError(t, json.Unmarshal(tokRec.Body.Bytes(), &body))
		accessTok, _ = body["access_token"].(string)
		refreshTok, _ = body["refresh_token"].(string)
		idTok, _ = body["id_token"].(string)
		return accessTok, refreshTok, idTok
	}

	callMe := func(bearer, cookie string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, xoPublicBase+"/auth/me", nil)
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: cookieName, Value: cookie})
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	// 1. Unscoped fcdev-cli login mints a 49-char opaque fc_at_... token + JWT id_token + refresh token.
	accessTok, refreshTok, idTok := doLogin("openid email profile offline_access")
	require.True(t, accesstokenstore.IsOpaqueToken(accessTok), "expected fc_at_... opaque token, got %q", accessTok)
	require.Len(t, accessTok, accesstokenstore.TokenLen)
	require.NotEmpty(t, refreshTok)
	require.Equal(t, 2, strings.Count(idTok, "."), "id_token remains a JWT")

	// 2. Transport separation: opaque bearer works on Authorization: Bearer, refused on fc_session cookie.
	meRec := callMe(accessTok, "")
	require.Equal(t, http.StatusOK, meRec.Code, meRec.Body.String())
	var me struct {
		PrincipalID string   `json:"principalId"`
		Email       string   `json:"email"`
		Tier        string   `json:"tier"`
		Roles       []string `json:"roles"`
		Permissions []string `json:"permissions"`
	}
	require.NoError(t, json.Unmarshal(meRec.Body.Bytes(), &me))
	assert.Equal(t, string(userEv.UserID), me.PrincipalID)
	assert.Equal(t, appCode+"@opaque.example.com", me.Email)
	assert.Equal(t, "ANCHOR", me.Tier)
	assert.ElementsMatch(t, []string{roleReadEv.Name, roleWriteEv.Name}, me.Roles)
	assert.ElementsMatch(t, []string{permRead, permWrite}, me.Permissions)

	cookieRec := callMe("", accessTok)
	assert.Equal(t, http.StatusUnauthorized, cookieRec.Code, "opaque bearer must never be accepted in fc_session cookie")

	// 3. /oauth/introspect and /oauth/userinfo accept fc_at_... tokens.
	introForm := url.Values{"token": {accessTok}, "client_id": {auth.FcdevCLIClientID}}
	introReq := httptest.NewRequest(http.MethodPost, xoPublicBase+"/oauth/introspect", strings.NewReader(introForm.Encode()))
	introReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	introRec := httptest.NewRecorder()
	r.ServeHTTP(introRec, introReq)
	require.Equal(t, http.StatusOK, introRec.Code, introRec.Body.String())
	var intro map[string]any
	require.NoError(t, json.Unmarshal(introRec.Body.Bytes(), &intro))
	assert.Equal(t, true, intro["active"])
	assert.Equal(t, string(userEv.UserID), intro["sub"])
	assert.ElementsMatch(t, []any{roleReadEv.Name, roleWriteEv.Name}, intro["roles"])

	uiReq := httptest.NewRequest(http.MethodGet, xoPublicBase+"/oauth/userinfo", nil)
	uiReq.Header.Set("Authorization", "Bearer "+accessTok)
	uiRec := httptest.NewRecorder()
	r.ServeHTTP(uiRec, uiReq)
	require.Equal(t, http.StatusOK, uiRec.Code, uiRec.Body.String())

	// 4. Live PG LISTEN/NOTIFY cache invalidation: updating role permissions reflects immediately on the SAME opaque token.
	_, err = usecaseop.Run(testpg.AnchorCtx(), uow, roleops.UpdateRole(roles),
		roleops.UpdateCommand{ID: roleReadEv.RoleID, Permissions: []string{permRead, permAdmin}}, testpg.TestEC())
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		rec := callMe(accessTok, "")
		if rec.Code != http.StatusOK {
			return false
		}
		var m struct {
			Permissions []string `json:"permissions"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &m)
		return assert.ObjectsAreEqualValues(3, len(m.Permissions))
	}, 3*time.Second, 25*time.Millisecond, "role update must invalidate authcache via PG NOTIFY")

	// 5. Explicit scope_mask narrowing: an opaque token with ScopeMask=[permRead]
	// narrows /auth/me and /oauth/introspect even though the user holds more.
	scopedTok, _, err := authProvider.AccessTokens().Create(ctx, accesstokenstore.CreateParams{
		PrincipalID:   string(userEv.UserID),
		OAuthClientID: auth.FcdevCLIClientID,
		ScopeMask:     []string{permRead},
		TTL:           time.Hour,
	})
	require.NoError(t, err)
	require.True(t, accesstokenstore.IsOpaqueToken(scopedTok))
	scopedRec := callMe(scopedTok, "")
	require.Equal(t, http.StatusOK, scopedRec.Code, scopedRec.Body.String())
	var scopedMe struct {
		Permissions []string `json:"permissions"`
	}
	require.NoError(t, json.Unmarshal(scopedRec.Body.Bytes(), &scopedMe))
	assert.Equal(t, []string{permRead}, scopedMe.Permissions)

	// Introspecting the narrowed opaque token reports the narrowed scope.
	scopedIntroForm := url.Values{"token": {scopedTok}, "client_id": {auth.FcdevCLIClientID}}
	scopedIntroReq := httptest.NewRequest(http.MethodPost, xoPublicBase+"/oauth/introspect", strings.NewReader(scopedIntroForm.Encode()))
	scopedIntroReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	scopedIntroRec := httptest.NewRecorder()
	r.ServeHTTP(scopedIntroRec, scopedIntroReq)
	require.Equal(t, http.StatusOK, scopedIntroRec.Code)
	var scopedIntro map[string]any
	require.NoError(t, json.Unmarshal(scopedIntroRec.Body.Bytes(), &scopedIntro))
	assert.Equal(t, true, scopedIntro["active"])
	assert.Equal(t, permRead, scopedIntro["scope"])

	// 6. Refresh-token revocation cascades to the opaque access token in that family (fcdev logout).
	revForm := url.Values{"token": {refreshTok}, "client_id": {auth.FcdevCLIClientID}}
	revReq := httptest.NewRequest(http.MethodPost, xoPublicBase+"/oauth/revoke", strings.NewReader(revForm.Encode()))
	revReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	revRec := httptest.NewRecorder()
	r.ServeHTTP(revRec, revReq)
	require.Equal(t, http.StatusOK, revRec.Code)

	assert.Equal(t, http.StatusUnauthorized, callMe(accessTok, "").Code, "revoking refresh token must immediately revoke family's opaque access tokens")
	// The separate login's scoped token (different family) stays live until revoked directly.
	assert.Equal(t, http.StatusOK, callMe(scopedTok, "").Code)

	// 7. Direct opaque access token revocation via /oauth/revoke.
	revTokForm := url.Values{"token": {scopedTok}, "client_id": {auth.FcdevCLIClientID}}
	revTokReq := httptest.NewRequest(http.MethodPost, xoPublicBase+"/oauth/revoke", strings.NewReader(revTokForm.Encode()))
	revTokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	revTokRec := httptest.NewRecorder()
	r.ServeHTTP(revTokRec, revTokReq)
	require.Equal(t, http.StatusOK, revTokRec.Code)
	assert.Equal(t, http.StatusUnauthorized, callMe(scopedTok, "").Code, "direct /oauth/revoke on fc_at_... must cut it off immediately")

	// 8. Principal InvalidateSessions cuts off newly minted opaque tokens too.
	freshTok, _, _ := doLogin("openid offline_access")
	require.Equal(t, http.StatusOK, callMe(freshTok, "").Code)
	_, err = principals.InvalidateSessions(ctx, userEv.UserID)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return callMe(freshTok, "").Code == http.StatusUnauthorized
	}, 3*time.Second, 25*time.Millisecond, "InvalidateSessions must revoke opaque access tokens immediately")
}
