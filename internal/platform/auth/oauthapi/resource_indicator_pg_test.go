//go:build integration

package oauthapi

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/grantstore"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/oauthresource"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal"
	principalops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal/operations"
	roledomain "github.com/flowcatalyst/flowcatalyst-go/internal/platform/role"
	roleops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/role/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/encryption"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// fakeResources is a ResourceFinder over a fixed set.
type fakeResources map[string]*oauthresource.Resource

func (f fakeResources) FindByURI(_ context.Context, uri string) (*oauthresource.Resource, error) {
	return f[uri], nil
}

const (
	resIssuer = "https://fc.example"
	resMCP    = "https://shop.example/mcp"
	resOther  = "https://other.example/mcp"
)

// resourceFixture: a principal holding a role of application "app_shop" (which
// grants shop:order:view) and a platform role; the resource resMCP belongs to
// app_shop, resOther to app_other, where the principal holds nothing.
type resourceFixture struct {
	s         *State
	principal string
	shopRole  string
	codes     *grantstore.AuthorizationCodeRepository
}

func newResourceFixture(t *testing.T, client *auth.OAuthClient) *resourceFixture {
	t.Helper()
	pool := testpg.Pool(t)
	principals := principal.NewRepository(pool)
	roles := roledomain.NewRepository(pool)
	uow := testpg.NewUoW(t)
	testpg.EnsureApplication(t, "resind")
	uniq := t.Name() + "-" + randomSuffix(t)[:8]
	shopEv, err := usecaseop.Run(testpg.AnchorCtx(), uow, roleops.CreateRole(roles),
		roleops.CreateCommand{ApplicationCode: "resind", RoleName: "shop-" + uniq, DisplayName: "Shop"}, testpg.TestEC())
	require.NoError(t, err)
	otherEv, err := usecaseop.Run(testpg.AnchorCtx(), uow, roleops.CreateRole(roles),
		roleops.CreateCommand{ApplicationCode: "resind", RoleName: "platform-" + uniq, DisplayName: "Platform"}, testpg.TestEC())
	require.NoError(t, err)
	userEv, err := usecaseop.Run(testpg.AnchorCtx(), uow, principalops.CreateUser(principals),
		principalops.CreateCommand{Email: "res-" + uniq + "@token.test", Scope: "ANCHOR"}, testpg.TestEC())
	require.NoError(t, err)
	_, err = usecaseop.Run(testpg.AnchorCtx(), uow, principalops.AssignRoles(principals, roles),
		principalops.AssignRolesCommand{UserID: userEv.UserID, Roles: []string{shopEv.Name, otherEv.Name}}, testpg.TestEC())
	require.NoError(t, err)

	if client.PrincipalID != nil {
		id := string(userEv.UserID)
		client.PrincipalID = &id
	}
	codes := grantstore.NewAuthorizationCodeRepository(pool)
	key := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	enc, err := encryption.New(key)
	require.NoError(t, err)
	shopRole := shopEv.Name
	s := &State{
		OAuthClients:  fakeClientFinder{client: client},
		Principals:    principals,
		AuthCodes:     codes,
		RefreshTokens: grantstore.NewRefreshTokenRepository(pool),
		Auth:          testAuthService(t),
		Encryption:    enc,
		BaseURL:       resIssuer,
		Resources: fakeResources{
			resMCP:   {ID: "ors_shop", URI: resMCP, ApplicationID: "app_shop", ApplicationCode: "shop", Name: "Shop tools"},
			resOther: {ID: "ors_other", URI: resOther, ApplicationID: "app_other", ApplicationCode: "other", Name: "Other tools"},
		},
		FilterRolesForApplications: func(_ context.Context, names, appIDs []string) ([]string, error) {
			out := []string{}
			for _, n := range names {
				if n == shopRole && len(appIDs) == 1 && appIDs[0] == "app_shop" {
					out = append(out, n)
				}
			}
			return out, nil
		},
		FlattenPermissions: func(_ context.Context, names []string) ([]string, error) {
			out := []string{}
			for _, n := range names {
				if n == shopRole {
					out = append(out, "shop:order:view", "shop:order:cancel")
				} else {
					out = append(out, "platform:admin:everything")
				}
			}
			return out, nil
		},
	}
	if client.ClientType == auth.OAuthClientConfidential {
		client.SetSecretRef(encrypted(t, s, "s3cr3t"))
	}
	return &resourceFixture{s: s, principal: string(userEv.UserID), shopRole: shopRole, codes: codes}
}

func tokenOf(t *testing.T, rr *httptest.ResponseRecorder) (map[string]any, map[string]any) {
	t.Helper()
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &body))
	return body, decodeClaims(t, body["access_token"].(string))
}

func oauthErrorOf(t *testing.T, rr *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error string `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &body), rr.Body.String())
	return body.Error
}

func ccClient() *auth.OAuthClient {
	placeholder := "set-by-fixture"
	return &auth.OAuthClient{
		ClientID: "oac_resind", Active: true, ClientType: auth.OAuthClientConfidential,
		PrincipalID: &placeholder,
	}
}

// docs/mcp-auth-spec.md section 3.3: a client_credentials token for a resource
// has the resource as aud and only the resource application's authority.
func TestResourceIndicator_ClientCredentials(t *testing.T) {
	f := newResourceFixture(t, ccClient())
	cc := func(extra url.Values) *httptest.ResponseRecorder {
		form := url.Values{"grant_type": {"client_credentials"}, "client_id": {"oac_resind"}, "client_secret": {"s3cr3t"}}
		maps.Copy(form, extra)
		return doTokenRequest(t, f.s, form)
	}

	// in a non-canonical spelling: matched canonically, aud is the canonical URI
	body, claims := tokenOf(t, cc(url.Values{"resource": {"HTTPS://Shop.Example:443/mcp"}}))
	assert.Equal(t, resMCP, claims["aud"])
	assert.Equal(t, "api", claims["token_use"])
	assert.Equal(t, []any{f.shopRole}, claims["roles"])
	assert.Equal(t, "shop:order:view shop:order:cancel", claims["scope"])
	assert.Equal(t, false, claims["all_applications"])
	assert.Equal(t, "shop:order:view shop:order:cancel", body["scope"])
	assert.Nil(t, claims["azp"])

	// a requested scope narrows within the application
	_, claims = tokenOf(t, cc(url.Values{"resource": {resMCP}, "scope": {"shop:order:view platform:admin:everything"}}))
	assert.Equal(t, "shop:order:view", claims["scope"])

	// the issuer, or no resource, is today's platform token
	_, claims = tokenOf(t, cc(url.Values{"resource": {resIssuer + "/"}}))
	assert.Equal(t, "flowcatalyst", claims["aud"])
	_, claims = tokenOf(t, cc(nil))
	assert.Equal(t, "flowcatalyst", claims["aud"])

	// refusals
	for name, tc := range map[string]struct {
		form url.Values
		want string
	}{
		"undeclared":            {url.Values{"resource": {"https://nowhere.example/mcp"}}, "invalid_target"},
		"two resources":         {url.Values{"resource": {resMCP, resOther}}, "invalid_target"},
		"not a URI":             {url.Values{"resource": {"shop"}}, "invalid_target"},
		"a fragment":            {url.Values{"resource": {resMCP + "#x"}}, "invalid_target"},
		"no permission there":   {url.Values{"resource": {resOther}}, "invalid_scope"},
		"scope outside the app": {url.Values{"resource": {resMCP}, "scope": {"platform:admin:everything"}}, "invalid_scope"},
	} {
		rr := cc(tc.form)
		assert.Equal(t, http.StatusBadRequest, rr.Code, "%s: %s", name, rr.Body.String())
		assert.Equal(t, tc.want, oauthErrorOf(t, rr), name)
	}
}

func apiAccessClient(appIDs ...string) *auth.OAuthClient {
	return &auth.OAuthClient{
		ClientID: "oac_agent", Active: true, APIAccess: true, ApplicationIDs: appIDs,
		RedirectURIs: []string{"https://agent.example/cb"},
		GrantTypes:   []string{"authorization_code", "refresh_token"},
	}
}

func (f *resourceFixture) code(t *testing.T, scope string, resource *string) string {
	t.Helper()
	raw := "resind-code-" + randomSuffix(t)
	c := grantstore.NewAuthorizationCode(raw, "oac_agent", f.principal, "https://agent.example/cb")
	c.Scope = &scope
	c.Resource = resource
	require.NoError(t, f.codes.Insert(t.Context(), c))
	return raw
}

func randomSuffix(t *testing.T) string {
	t.Helper()
	b := make([]byte, 12)
	_, err := rand.Read(b)
	require.NoError(t, err)
	return hex.EncodeToString(b)
}

// docs/mcp-auth-spec.md sections 3.2 and 3.4: a code issued for a resource
// redeems only for it, its refresh family stays bound to it, and a request
// for another resource consumes nothing.
func TestResourceIndicator_CodeAndRefresh(t *testing.T) {
	f := newResourceFixture(t, apiAccessClient())
	mcp := resMCP
	redeem := func(code string, extra url.Values) *httptest.ResponseRecorder {
		form := url.Values{
			"grant_type": {"authorization_code"}, "code": {code},
			"redirect_uri": {"https://agent.example/cb"}, "client_id": {"oac_agent"},
		}
		maps.Copy(form, extra)
		return doTokenRequest(t, f.s, form)
	}

	// a code for another resource, or for the platform, is refused
	rr := redeem(f.code(t, "openid offline_access", &mcp), url.Values{"resource": {resOther}})
	assert.Equal(t, "invalid_target", oauthErrorOf(t, rr))
	rr = redeem(f.code(t, "openid offline_access", nil), url.Values{"resource": {resMCP}})
	assert.Equal(t, "invalid_target", oauthErrorOf(t, rr))

	// the bound resource, named again or not
	body, claims := tokenOf(t, redeem(f.code(t, "openid offline_access", &mcp), url.Values{"resource": {resMCP}}))
	assert.Equal(t, resMCP, claims["aud"])
	assert.Equal(t, "oac_agent", claims["azp"])
	assert.Equal(t, []any{f.shopRole}, claims["roles"])
	assert.Equal(t, "openid offline_access shop:order:view shop:order:cancel", body["scope"])
	refresh, _ := body["refresh_token"].(string)
	require.NotEmpty(t, refresh)

	// refresh for another resource: refused, and the token is not consumed
	rr = doTokenRequest(t, f.s, url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {refresh},
		"client_id": {"oac_agent"}, "resource": {resOther},
	})
	assert.Equal(t, "invalid_target", oauthErrorOf(t, rr))
	rr = doTokenRequest(t, f.s, url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {refresh},
		"client_id": {"oac_agent"}, "resource": {resIssuer},
	})
	assert.Equal(t, "invalid_target", oauthErrorOf(t, rr))

	// refresh without naming it keeps the resource
	body, claims = tokenOf(t, doTokenRequest(t, f.s, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refresh}, "client_id": {"oac_agent"},
	}))
	assert.Equal(t, resMCP, claims["aud"])
	assert.Equal(t, []any{f.shopRole}, claims["roles"])
	next, _ := body["refresh_token"].(string)
	require.NotEmpty(t, next)
	_, claims = tokenOf(t, doTokenRequest(t, f.s, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {next}, "client_id": {"oac_agent"}, "resource": {"https://SHOP.example/mcp"},
	}))
	assert.Equal(t, resMCP, claims["aud"])

	// a code without a resource still yields the platform's interactive token
	_, claims = tokenOf(t, redeem(f.code(t, "openid", nil), nil))
	assert.Equal(t, "flowcatalyst", claims["aud"])
}

// docs/mcp-auth-spec.md section 3.2: in a person's name only an apiAccess
// client asks for a resource, and only one of its applications.
func TestResourceIndicator_AuthorizeWhoMayAsk(t *testing.T) {
	authorize := func(client *auth.OAuthClient, resource string) *url.URL {
		s := &State{
			OAuthClients: fakeClientFinder{client: client}, BaseURL: resIssuer,
			PendingAuth: grantstore.NewPendingAuthRepository(testpg.Pool(t)), Resources: fakeResources{
				resMCP: {URI: resMCP, ApplicationID: "app_shop"},
			},
		}
		q := url.Values{
			"response_type": {"code"}, "client_id": {"oac_agent"}, "redirect_uri": {"https://agent.example/cb"},
			"state": {"st"}, "code_challenge": {"E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"}, "code_challenge_method": {"S256"},
			"resource": {resource},
		}
		rec := httptest.NewRecorder()
		s.Authorize(rec, httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+q.Encode(), nil))
		loc, err := url.Parse(rec.Header().Get("Location"))
		require.NoError(t, err)
		return loc
	}
	plain := apiAccessClient()
	plain.APIAccess = false
	for name, tc := range map[string]struct {
		client   *auth.OAuthClient
		resource string
	}{
		"not apiAccess":         {plain, resMCP},
		"another application":   {apiAccessClient("app_other"), resMCP},
		"undeclared resource":   {apiAccessClient(), "https://nowhere.example/mcp"},
		"query in the resource": {apiAccessClient(), resMCP + "?x=1"},
	} {
		loc := authorize(tc.client, tc.resource)
		assert.Equal(t, "invalid_target", loc.Query().Get("error"), "%s: %s", name, loc)
		assert.Equal(t, resIssuer, loc.Query().Get("iss"), name)
	}
	// allowed: no session, so it goes on to sign in, carrying the resource
	for _, c := range []*auth.OAuthClient{apiAccessClient(), apiAccessClient("app_shop")} {
		loc := authorize(c, resMCP)
		assert.Empty(t, loc.Query().Get("error"), loc.String())
		assert.Equal(t, resMCP, loc.Query().Get("resource"), "the sign-in carries the resource: %s", loc)
	}
}

// docs/mcp-auth-spec.md section 3.3: with a session, a resource the person
// holds no permission of is access_denied at once; otherwise the code is bound
// to the resource and redeems to a token for it.
func TestResourceIndicator_AuthorizeWithSession(t *testing.T) {
	f := newResourceFixture(t, apiAccessClient())
	f.s.PendingAuth = grantstore.NewPendingAuthRepository(testpg.Pool(t))
	f.s.ValidateSession = func(_ context.Context, tok string, _ bool) (string, time.Time, bool) {
		return f.principal, time.Now(), tok == "sess"
	}
	pk := newPKCE(t)
	authorize := func(resource string) *url.URL {
		q := url.Values{
			"response_type": {"code"}, "client_id": {"oac_agent"}, "redirect_uri": {"https://agent.example/cb"},
			"state": {"st"}, "scope": {"openid"}, "code_challenge": {pk.challenge}, "code_challenge_method": {"S256"},
			"resource": {resource},
		}
		req := httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+q.Encode(), nil)
		req.AddCookie(&http.Cookie{Name: "fc_session", Value: "sess"})
		rec := httptest.NewRecorder()
		f.s.Authorize(rec, req)
		require.Equal(t, http.StatusTemporaryRedirect, rec.Code, rec.Body.String())
		loc, err := url.Parse(rec.Header().Get("Location"))
		require.NoError(t, err)
		return loc
	}

	loc := authorize(resOther)
	assert.Equal(t, "access_denied", loc.Query().Get("error"), loc.String())
	assert.Empty(t, loc.Query().Get("code"))

	loc = authorize(resMCP)
	code := loc.Query().Get("code")
	require.NotEmpty(t, code, loc.String())
	assert.Equal(t, resIssuer, loc.Query().Get("iss"))
	_, claims := tokenOf(t, doTokenRequest(t, f.s, url.Values{
		"grant_type": {"authorization_code"}, "code": {code},
		"redirect_uri": {"https://agent.example/cb"}, "client_id": {"oac_agent"}, "code_verifier": {pk.verifier},
		"resource": {resMCP},
	}))
	assert.Equal(t, resMCP, claims["aud"])
	assert.Equal(t, "shop:order:view shop:order:cancel", claims["scope"])
}
