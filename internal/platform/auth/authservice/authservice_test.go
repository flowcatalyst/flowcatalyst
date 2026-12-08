package authservice

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"strings"
	"testing"
	"time"

	fcrole "github.com/flowcatalyst/flowcatalyst-go/internal/platform/role"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/jwtkeys"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/serviceaccount"
)

func genRSAPEMs(t *testing.T) (privPEM, pubPEM string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	privDER := x509.MarshalPKCS1PrivateKey(key)
	privPEM = string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: privDER}))
	pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatalf("marshal public: %v", err)
	}
	pubPEM = string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}))
	return privPEM, pubPEM
}

func anchorUser() *principal.Principal {
	p := principal.NewUser("admin@example.com", principal.ScopeAnchor)
	p.Roles = []serviceaccount.RoleAssignment{{Role: fcrole.MustParseName("platform:admin")}, {Role: fcrole.MustParseName("operant:viewer")}}
	// The `applications` claim is the principal's explicit application bindings
	// (iam_principal_application_access), not derived from role-name prefixes.
	p.AccessibleApplicationIDs = []ids.ApplicationID{"app_alpha", "app_beta"}
	// NewUser grants no application access; this admin holds all of them.
	p.AllApplications = true
	return p
}

func newRS256(t *testing.T) *AuthService {
	t.Helper()
	priv, pub := genRSAPEMs(t)
	cfg := DefaultConfig()
	cfg.RSAPrivateKeyPEM = priv
	cfg.RSAPublicKeyPEM = pub
	svc, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if svc.Algorithm() != "RS256" {
		t.Fatalf("want RS256, got %s", svc.Algorithm())
	}
	return svc
}

func TestGenerateAndValidateAccessToken(t *testing.T) {
	svc := newRS256(t)
	p := anchorUser()

	tok, err := svc.GenerateAccessToken(p)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	claims, err := svc.ValidateToken(tok)
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	if claims.Subject != string(p.ID) {
		t.Errorf("sub = %q, want %q", claims.Subject, p.ID)
	}
	if claims.Tier != "ANCHOR" {
		t.Errorf("tier = %q, want ANCHOR", claims.Tier)
	}
	if claims.PrincipalType != "USER" {
		t.Errorf("type = %q, want USER", claims.PrincipalType)
	}
	if claims.ID == "" {
		t.Error("jti is empty")
	}
	if claims.Aud != "flowcatalyst" {
		t.Errorf("aud = %q, want flowcatalyst", claims.Aud)
	}
	if len(claims.Clients) != 1 || claims.Clients[0] != "*" {
		t.Errorf("clients = %v, want [*]", claims.Clients)
	}
	// anchorUser holds all-applications — so the
	// claim is the "*" sentinel rather than the explicit binding list, exactly
	// as `clients` is for an anchor principal.
	if len(claims.Applications) != 1 || claims.Applications[0] != "*" {
		t.Errorf("applications = %v, want [*]", claims.Applications)
	}
	if !claims.AllApplications {
		t.Errorf("all_applications = false, want true (anchor user with all-applications)")
	}
}

// TestAccessTokenWireShape asserts the raw JSON payload: aud is a bare string
// (not an array), type/jti present, clients/roles/applications always present.
// Tenancy rides "tier" (was "scope"); "scope" now carries granted permissions
// and is omitted when a token is minted without one (the GenerateAccessToken
// path here). The legacy "permissions" array claim is never emitted.
func TestAccessTokenWireShape(t *testing.T) {
	svc := newRS256(t)
	tok, err := svc.GenerateAccessToken(anchorUser())
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	payload := decodeJWTPayload(t, tok)

	if _, ok := payload["aud"].(string); !ok {
		t.Errorf("aud must be a bare string, got %T (%v)", payload["aud"], payload["aud"])
	}
	for _, k := range []string{"type", "jti", "nbf", "iat", "exp", "iss", "sub", "tier", "name", "clients", "roles", "applications"} {
		if _, ok := payload[k]; !ok {
			t.Errorf("missing required claim %q", k)
		}
	}
	if payload["type"] != "USER" {
		t.Errorf(`type = %v, want "USER"`, payload["type"])
	}
	if _, ok := payload["scope"]; ok {
		t.Error("scope claim must be omitted when no scope is granted")
	}
	if _, ok := payload["permissions"]; ok {
		t.Error("permissions claim must NOT be present")
	}
}

// TestAccessTokenScopeClaim asserts that a token minted with a granted scope
// carries those permissions on the space-delimited "scope" claim and round-
// trips through validation.
func TestAccessTokenScopeClaim(t *testing.T) {
	svc := newRS256(t)
	granted := []string{"platform:messaging:event-type:view", "platform:billing:invoice:read"}

	tok, err := svc.GenerateAccessTokenWithScope(anchorUser(), granted)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	payload := decodeJWTPayload(t, tok)
	if got, want := payload["scope"], strings.Join(granted, " "); got != want {
		t.Errorf("scope = %v, want %q", got, want)
	}

	claims, err := svc.ValidateToken(tok)
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	if claims.Scope != strings.Join(granted, " ") {
		t.Errorf("claims.Scope = %q, want %q", claims.Scope, strings.Join(granted, " "))
	}
}

func TestClientScopeClients(t *testing.T) {
	svc := newRS256(t)
	cid := "clt_123"
	p := principal.NewUser("u@example.com", principal.ScopeClient)
	p.ClientID = ids.PtrOf[ids.ClientID](&cid)
	p.ClientIdentifierMap = map[ids.ClientID]string{ids.ClientID(cid): "acme"}

	tok, err := svc.GenerateAccessToken(p)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	claims, err := svc.ValidateToken(tok)
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	if claims.Tier != "CLIENT" {
		t.Errorf("tier = %q, want CLIENT", claims.Tier)
	}
	if len(claims.Clients) != 1 || claims.Clients[0] != "clt_123:acme" {
		t.Errorf(`clients = %v, want ["clt_123:acme"]`, claims.Clients)
	}
}

func TestServicePrincipalOmitsEmail(t *testing.T) {
	svc := newRS256(t)
	p := principal.NewService("svc_1", "ci-bot")
	tok, err := svc.GenerateAccessToken(p)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	payload := decodeJWTPayload(t, tok)
	if _, ok := payload["email"]; ok {
		t.Error("SERVICE principal token must omit email")
	}
	if payload["type"] != "SERVICE" {
		t.Errorf(`type = %v, want "SERVICE"`, payload["type"])
	}
}

func TestHS256Fallback(t *testing.T) {
	cfg := DefaultConfig()
	cfg.SecretKey = "dev-secret-key-for-tests-only-32b!"
	svc, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if svc.Algorithm() != "HS256" {
		t.Fatalf("want HS256, got %s", svc.Algorithm())
	}
	tok, err := svc.GenerateAccessToken(anchorUser())
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if _, err := svc.ValidateToken(tok); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if len(svc.AllJWKSKeys()) != 0 {
		t.Error("HS256 service must expose no JWKS keys")
	}
}

func TestKeyRotationValidatesPreviousKey(t *testing.T) {
	// A token minted by the "previous" service must validate against a
	// "current" service that lists the previous key for rotation.
	prevPriv, prevPub := genRSAPEMs(t)
	curPriv, curPub := genRSAPEMs(t)

	prevCfg := DefaultConfig()
	prevCfg.RSAPrivateKeyPEM = prevPriv
	prevCfg.RSAPublicKeyPEM = prevPub
	prevSvc, err := New(prevCfg)
	if err != nil {
		t.Fatalf("prev New: %v", err)
	}
	oldToken, err := prevSvc.GenerateAccessToken(anchorUser())
	if err != nil {
		t.Fatalf("generate old token: %v", err)
	}

	curCfg := DefaultConfig()
	curCfg.RSAPrivateKeyPEM = curPriv
	curCfg.RSAPublicKeyPEM = curPub
	curCfg.RSAPublicKeyPreviousPEM = prevPub
	curSvc, err := New(curCfg)
	if err != nil {
		t.Fatalf("cur New: %v", err)
	}

	if _, err := curSvc.ValidateToken(oldToken); err != nil {
		t.Fatalf("current service should validate token signed by previous key: %v", err)
	}
	if got := len(curSvc.AllJWKSKeys()); got != 2 {
		t.Errorf("JWKS should expose current + previous = 2 keys, got %d", got)
	}
}

func TestKeyIDIsDeterministicSHA256Prefix(t *testing.T) {
	_, pub := genRSAPEMs(t)
	// The kid of a key configured as canonical PKIX PEM is the SHA-256 prefix
	// of that text — the live kid of every deployment, which must not move.
	want := independentKeyID(pub)
	key, err := jwtkeys.ParsePublic(jwtkeys.RS256, "", []byte(pub))
	if err != nil {
		t.Fatal(err)
	}
	kid := jwtkeys.LegacyRSAKeyID(key.Public.(*rsa.PublicKey))
	if kid != want {
		t.Errorf("kid = %q, want %q", kid, want)
	}
	if len(kid) != 22 {
		t.Errorf("kid length = %d, want 22 (base64url of 16 bytes)", len(kid))
	}
}

func TestIDTokenShape(t *testing.T) {
	svc := newRS256(t)
	nonce := "n-0S6_WzA2Mj"
	tok, err := svc.GenerateIDToken(anchorUser(), "clt_rp", &nonce)
	if err != nil {
		t.Fatalf("generate id token: %v", err)
	}
	payload := decodeJWTPayload(t, tok)
	if payload["aud"] != "clt_rp" {
		t.Errorf("aud = %v, want clt_rp", payload["aud"])
	}
	if payload["azp"] != "clt_rp" {
		t.Errorf("azp = %v, want clt_rp", payload["azp"])
	}
	if payload["nonce"] != nonce {
		t.Errorf("nonce = %v, want %v", payload["nonce"], nonce)
	}
	if _, ok := payload["nbf"]; ok {
		t.Error("ID token must not carry nbf (wire contract)")
	}
	if _, ok := payload["jti"]; ok {
		t.Error("ID token must not carry jti (wire contract)")
	}
	if payload["email_verified"] != true {
		t.Errorf("email_verified = %v, want true", payload["email_verified"])
	}
}

func TestGenerateIDTokenWithRolesOverridesRolesClaim(t *testing.T) {
	svc := newRS256(t)
	tok, err := svc.GenerateIDTokenWithRoles(anchorUser(), "clt_rp", nil, []string{"za-logistics:orders-admin"}, time.Time{}, "")
	if err != nil {
		t.Fatalf("generate id token: %v", err)
	}
	payload := decodeJWTPayload(t, tok)
	roles, ok := payload["roles"].([]any)
	if !ok || len(roles) != 1 || roles[0] != "za-logistics:orders-admin" {
		t.Errorf("roles = %v, want [za-logistics:orders-admin]", payload["roles"])
	}
}

func TestGenerateIDTokenWithRolesEmptyStaysEmptyArray(t *testing.T) {
	svc := newRS256(t)
	tok, err := svc.GenerateIDTokenWithRoles(anchorUser(), "clt_rp", nil, nil, time.Time{}, "")
	if err != nil {
		t.Fatalf("generate id token: %v", err)
	}
	payload := decodeJWTPayload(t, tok)
	roles, ok := payload["roles"].([]any)
	if !ok || len(roles) != 0 {
		t.Errorf("roles = %v, want [] (present, empty — not null)", payload["roles"])
	}
}

func TestIDTokenExpiryIsFiveMinutesIndependentOfAccessToken(t *testing.T) {
	svc := newRS256(t)

	idTok, err := svc.GenerateIDToken(anchorUser(), "clt_rp", nil)
	if err != nil {
		t.Fatalf("generate id token: %v", err)
	}
	idPayload := decodeJWTPayload(t, idTok)
	idExp, idIat := numericClaim(t, idPayload, "exp"), numericClaim(t, idPayload, "iat")
	if got := idExp - idIat; got != 300 {
		t.Errorf("id_token exp-iat = %v, want 300 (5 minutes)", got)
	}

	accessTok, err := svc.GenerateAccessToken(anchorUser())
	if err != nil {
		t.Fatalf("generate access token: %v", err)
	}
	accessPayload := decodeJWTPayload(t, accessTok)
	accessExp, accessIat := numericClaim(t, accessPayload, "exp"), numericClaim(t, accessPayload, "iat")
	if got := accessExp - accessIat; got != 3600 {
		t.Errorf("access_token exp-iat = %v, want 3600 (unchanged by the id_token TTL split)", got)
	}
}

// ─── helpers ────────────────────────────────────────────────────────────

func numericClaim(t *testing.T, payload map[string]any, key string) int64 {
	t.Helper()
	v, ok := payload[key].(float64)
	if !ok {
		t.Fatalf("claim %q missing or not numeric: %v", key, payload[key])
	}
	return int64(v)
}

func decodeJWTPayload(t *testing.T, token string) map[string]any {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("malformed JWT: %d parts", len(parts))
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	return m
}

func independentKeyID(pubPEM string) string {
	h := sha256.Sum256([]byte(pubPEM))
	return base64.RawURLEncoding.EncodeToString(h[:16])
}

// TestAPITokenUseMarker asserts authority-bearing tokens are tagged
// token_use="api" (the class the platform API middleware accepts).
func TestAPITokenUseMarker(t *testing.T) {
	svc := newRS256(t)
	for _, tc := range []struct {
		name string
		tok  func() (string, error)
	}{
		{"GenerateAccessToken", func() (string, error) { return svc.GenerateAccessToken(anchorUser()) }},
		{"GenerateAccessTokenWithScope", func() (string, error) {
			return svc.GenerateAccessTokenWithScope(anchorUser(), []string{"platform:iam:role:view"})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tok, err := tc.tok()
			if err != nil {
				t.Fatalf("mint: %v", err)
			}
			if got := decodeJWTPayload(t, tok)["token_use"]; got != TokenUseAPI {
				t.Errorf("token_use = %v, want %q", got, TokenUseAPI)
			}
		})
	}
}

// TestIdentityAccessTokenCarriesNoAuthority is the core of the "interactive
// logins can't call the API" guarantee: an identity token is tagged
// token_use="identity", carries the principal's identity (sub/tier/type/name/
// email) but NONE of its authority — empty roles/clients/applications, no
// scope, all_applications=false — regardless of how privileged the principal
// is.
func TestIdentityAccessTokenCarriesNoAuthority(t *testing.T) {
	svc := newRS256(t)
	p := anchorUser() // maximally privileged: anchor tier, roles, apps
	tok, err := svc.GenerateIdentityAccessToken(p)
	if err != nil {
		t.Fatalf("mint: %v", err)
	}

	// Parsed-claim view: authority fields empty, identity fields intact.
	claims, err := svc.ValidateToken(tok)
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	if claims.TokenUse != TokenUseIdentity {
		t.Errorf("token_use = %q, want %q", claims.TokenUse, TokenUseIdentity)
	}
	if len(claims.Roles) != 0 {
		t.Errorf("roles = %v, want empty", claims.Roles)
	}
	if len(claims.Clients) != 0 {
		t.Errorf("clients = %v, want empty", claims.Clients)
	}
	if len(claims.Applications) != 0 {
		t.Errorf("applications = %v, want empty", claims.Applications)
	}
	if claims.Scope != "" {
		t.Errorf("scope = %q, want empty", claims.Scope)
	}
	if claims.AllApplications {
		t.Error("all_applications = true, want false on an identity token")
	}
	if claims.Subject != string(p.ID) {
		t.Errorf("sub = %q, want %q (identity must survive)", claims.Subject, p.ID)
	}
	if claims.Tier != "ANCHOR" {
		t.Errorf("tier = %q, want ANCHOR", claims.Tier)
	}

	// Raw-payload view: the scope claim must be absent entirely (not "").
	if _, ok := decodeJWTPayload(t, tok)["scope"]; ok {
		t.Error("scope claim must be omitted on an identity token")
	}
}

// TestIDTokenAuthTimeAndUpdatedAt pins that the two time claims report real
// events rather than the moment of minting. auth_time is what an RP evaluates
// max_age against, so re-stamping it per mint made a long-running session look
// freshly authenticated on every refresh; updated_at re-stamped likewise made
// every login look like a profile change.
func TestIDTokenAuthTimeAndUpdatedAt(t *testing.T) {
	svc := newRS256(t)
	signedInAt := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Second)
	modifiedAt := time.Now().UTC().Add(-72 * time.Hour).Truncate(time.Second)

	p := anchorUser()
	p.UpdatedAt = modifiedAt

	tok, err := svc.GenerateIDTokenWithRoles(p, "clt_rp", nil, nil, signedInAt, "")
	if err != nil {
		t.Fatalf("GenerateIDTokenWithRoles: %v", err)
	}
	claims := decodeIDTokenTimes(t, tok)

	if claims.AuthTime != signedInAt.Unix() {
		t.Errorf("auth_time = %d, want the sign-in time %d", claims.AuthTime, signedInAt.Unix())
	}
	if claims.UpdatedAt != modifiedAt.Unix() {
		t.Errorf("updated_at = %d, want the principal's %d", claims.UpdatedAt, modifiedAt.Unix())
	}

	// A caller that cannot determine the sign-in time passes the zero value
	// and gets now — a fallback, not a silent lie about a known time.
	tok, err = svc.GenerateIDTokenWithRoles(p, "clt_rp", nil, nil, time.Time{}, "")
	if err != nil {
		t.Fatalf("GenerateIDTokenWithRoles: %v", err)
	}
	claims = decodeIDTokenTimes(t, tok)
	if delta := time.Now().UTC().Unix() - claims.AuthTime; delta < 0 || delta > 5 {
		t.Errorf("zero auth_time should fall back to now, got %d (delta %ds)", claims.AuthTime, delta)
	}
}

func decodeIDTokenTimes(t *testing.T, token string) struct {
	AuthTime  int64 `json:"auth_time"`
	UpdatedAt int64 `json:"updated_at"`
} {
	t.Helper()
	var out struct {
		AuthTime  int64 `json:"auth_time"`
		UpdatedAt int64 `json:"updated_at"`
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("malformed JWT: %d parts", len(parts))
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	return out
}

// TestApplicationsClaimShape pins the wire form of `applications`: "*" for an
// all-applications principal, "id:code" pairs for a scoped one — mirroring
// `clients`, so a consumer reads the human-meaningful half without a lookup.
// An id whose code is unknown degrades to the bare id rather than vanishing,
// since dropping it would silently narrow the principal's access.
func TestApplicationsClaimShape(t *testing.T) {
	svc := newRS256(t)

	scoped := anchorUser()
	scoped.AllApplications = false
	scoped.AccessibleApplicationIDs = []ids.ApplicationID{"app_alpha", "app_beta", "app_orphan"}
	scoped.ApplicationCodeMap = map[ids.ApplicationID]string{"app_alpha": "alpha", "app_beta": "beta"}

	tok, err := svc.GenerateAccessToken(scoped)
	if err != nil {
		t.Fatalf("GenerateAccessToken: %v", err)
	}
	claims, err := svc.ValidateToken(tok)
	if err != nil {
		t.Fatalf("ValidateToken: %v", err)
	}
	want := []string{"app_alpha:alpha", "app_beta:beta", "app_orphan"}
	if len(claims.Applications) != len(want) {
		t.Fatalf("applications = %v, want %v", claims.Applications, want)
	}
	for i := range want {
		if claims.Applications[i] != want[i] {
			t.Errorf("applications[%d] = %q, want %q", i, claims.Applications[i], want[i])
		}
	}
	if claims.AllApplications {
		t.Error("all_applications must stay false for a scoped principal")
	}
}

// A portal identity is a token subject of its own kind: its "ptu_" id is the
// sub, it is presented as a plain USER, and it carries no authority.
func TestPortalSubjectTokens(t *testing.T) {
	svc := newRS256(t)
	sub := PortalSubject{ID: "ptu_ABC123", Name: "Pat Portal", Email: "pat@example.test", UpdatedAt: time.Unix(1_700_000_000, 0)}

	access, err := svc.GeneratePortalAccessToken(sub, "oauth-client", "")
	if err != nil {
		t.Fatalf("access token: %v", err)
	}
	claims, err := svc.ValidateToken(access)
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	if claims.Subject != "ptu_ABC123" || claims.PrincipalType != "USER" || claims.Tier != "" {
		t.Errorf("sub/type/tier = %q/%q/%q", claims.Subject, claims.PrincipalType, claims.Tier)
	}
	if claims.TokenUse != TokenUseIdentity {
		t.Errorf("token_use = %q, want identity", claims.TokenUse)
	}
	if len(claims.Clients) != 0 || len(claims.Roles) != 0 || len(claims.Applications) != 0 {
		t.Errorf("portal access token carries authority: %+v", claims)
	}
	if claims.Email == nil || *claims.Email != "pat@example.test" {
		t.Errorf("email = %v", claims.Email)
	}

	idTok, err := svc.GeneratePortalIDToken(sub, "oauth-client", nil, time.Time{}, PortalIDClaims{}, "")
	if err != nil {
		t.Fatalf("id token: %v", err)
	}
	p := decodeJWTPayload(t, idTok)
	if p["sub"] != "ptu_ABC123" || p["updated_at"] != float64(1_700_000_000) {
		t.Errorf("sub/updated_at = %v/%v", p["sub"], p["updated_at"])
	}
	for _, k := range []string{"roles", "clients", "applications"} {
		if arr, _ := p[k].([]any); len(arr) != 0 {
			t.Errorf("%s = %v, want empty", k, p[k])
		}
	}
	if _, ok := p["client_id"]; ok {
		t.Error("portal id token must not carry a home client_id")
	}
}
