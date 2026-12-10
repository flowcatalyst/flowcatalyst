package authservice

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/jwtkeys"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal"
)

func accessAlgSvc(t *testing.T, withMLDSA bool) *AuthService {
	t.Helper()
	return accessAlgSvcDefault(t, withMLDSA, "")
}

// accessAlgSvcDefault is accessAlgSvc with the platform default access-token
// algorithm (FC_JWT_ACCESS_TOKEN_ALG) set to platformAlg.
func accessAlgSvcDefault(t *testing.T, withMLDSA bool, platformAlg string) *AuthService {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		Issuer: "https://fc.example", Audience: "https://fc.example",
		RSAPrivateKeyPEM: string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})),
		AccessTokenAlg:   platformAlg,
	}
	if withMLDSA {
		b, err := GenerateMLDSAPrivateKeyPEM()
		if err != nil {
			t.Fatal(err)
		}
		cfg.MLDSAPrivateKeyPEM = string(b)
	}
	svc, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func hdr(t *testing.T, tok string) map[string]any {
	t.Helper()
	seg, _, _ := strings.Cut(tok, ".")
	b, err := base64.RawURLEncoding.DecodeString(seg)
	if err != nil {
		t.Fatal(err)
	}
	var h map[string]any
	if err := json.Unmarshal(b, &h); err != nil {
		t.Fatal(err)
	}
	return h
}

func TestAccessTokenAlgPerClient(t *testing.T) {
	svc := accessAlgSvc(t, true)
	p := principal.NewUser("u@example.com", principal.ScopeAnchor)
	scope := []string{"platform:iam:role:view"}
	ml, _ := svc.keys.Signing(jwtkeys.MLDSA65)

	for _, tc := range []struct{ alg, want string }{
		{"", "RS256"}, {"RS256", "RS256"}, {"ML-DSA-65", "ML-DSA-65"},
	} {
		api, err := svc.GenerateAccessTokenWithScopeFor(p, scope, "clt_x", tc.alg)
		if err != nil {
			t.Fatalf("api %q: %v", tc.alg, err)
		}
		ident, err := svc.GenerateIdentityAccessTokenFor(p, "clt_x", tc.alg)
		if err != nil {
			t.Fatalf("identity %q: %v", tc.alg, err)
		}
		for name, tok := range map[string]string{"api": api, "identity": ident} {
			if got := hdr(t, tok)["alg"]; got != tc.want {
				t.Errorf("%s token for %q: alg %v, want %s", name, tc.alg, got, tc.want)
			}
			if tc.want == "ML-DSA-65" && hdr(t, tok)["kid"] != ml.KID {
				t.Errorf("%s token: kid %v, want the active ML-DSA key %s", name, hdr(t, tok)["kid"], ml.KID)
			}
		}
		if _, err := svc.ValidateToken(api); err != nil {
			t.Errorf("platform bearer verification refused the %s access token: %v", tc.want, err)
		}
	}
	if !slices.Contains(svc.BearerAlgs(), "ML-DSA-65") || slices.Contains(svc.BearerAlgs(), "HS256") {
		t.Errorf("bearer algs = %v", svc.BearerAlgs())
	}

	// The ID token and the access token choose independently.
	idTok, err := svc.GenerateIDTokenWithRoles(p, "clt_x", nil, nil, time.Time{}, "ML-DSA-65")
	if err != nil {
		t.Fatal(err)
	}
	if hdr(t, idTok)["alg"] != "ML-DSA-65" {
		t.Error("ID token alg")
	}
	if _, err := svc.ValidateToken(idTok); err == nil {
		t.Error("an ML-DSA-65 ID token must not validate as a platform bearer")
	}
}

func TestAccessTokenAlgFailsClosedWithoutKey(t *testing.T) {
	svc := accessAlgSvc(t, false)
	p := principal.NewUser("u@example.com", principal.ScopeAnchor)
	tok, err := svc.GenerateAccessTokenWithScopeFor(p, nil, "clt_x", "ML-DSA-65")
	if !errors.Is(err, ErrSigningAlgUnavailable) || tok != "" {
		t.Fatalf("tok=%q err=%v, want ErrSigningAlgUnavailable and no token", tok, err)
	}
	if _, err := svc.GenerateIdentityAccessTokenFor(p, "clt_x", "ML-DSA-65"); !errors.Is(err, ErrSigningAlgUnavailable) {
		t.Fatalf("identity: %v", err)
	}
	if _, err := svc.GeneratePortalAccessToken(PortalSubject{ID: "ptu_1"}, "clt_x", "ML-DSA-65"); !errors.Is(err, ErrSigningAlgUnavailable) {
		t.Fatalf("portal: %v", err)
	}
	if got := svc.AccessTokenSigningAlgs(); !slices.Equal(got, []string{"RS256"}) {
		t.Errorf("AccessTokenSigningAlgs = %v", got)
	}
}

// Field access tokens are RS256 whatever the keyring holds or clients choose.
func TestFieldAccessTokenStaysRS256WithMLDSAKey(t *testing.T) {
	svc := accessAlgSvc(t, true)
	tok, err := svc.GenerateFieldAccessToken(FieldSubject{WorkerID: "fw_1", AppCode: "app", DeviceMode: "UNENROLLED", AuthTime: time.Now(), JKT: "j"})
	if err != nil {
		t.Fatal(err)
	}
	if got := hdr(t, tok)["alg"]; got != "RS256" {
		t.Fatalf("field token alg = %v, want RS256", got)
	}
	// Client assertions likewise.
	ca, err := svc.SignClientAssertion("sub", "aud", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if got := hdr(t, ca)["alg"]; got != "RS256" {
		t.Fatalf("client assertion alg = %v", got)
	}
}

func TestAccessTokenSigningAlgsAdvertised(t *testing.T) {
	if got := accessAlgSvc(t, true).AccessTokenSigningAlgs(); !slices.Equal(got, []string{"RS256", "ML-DSA-65"}) {
		t.Errorf("got %v", got)
	}
}

// FC_JWT_ACCESS_TOKEN_ALG=ML-DSA-65 makes ML-DSA-65 the platform default: every
// access token with no client setting (and every one minted with no client in
// hand) is ML-DSA-65, a client's explicit RS256 still wins, and field tokens
// and client assertions stay RS256.
func TestAccessTokenAlgPlatformDefaultMLDSA(t *testing.T) {
	svc := accessAlgSvcDefault(t, true, jwtkeys.MLDSA65)
	p := principal.NewUser("u@example.com", principal.ScopeAnchor)
	ml, _ := svc.keys.Signing(jwtkeys.MLDSA65)

	noClient := map[string]func() (string, error){
		"GenerateAccessToken":          func() (string, error) { return svc.GenerateAccessToken(p) },
		"GenerateAccessTokenWithScope": func() (string, error) { return svc.GenerateAccessTokenWithScope(p, []string{"a:b:c:d"}) },
		"GenerateIdentityAccessToken":  func() (string, error) { return svc.GenerateIdentityAccessToken(p) },
		"client with no setting":       func() (string, error) { return svc.GenerateAccessTokenWithScopeFor(p, nil, "clt_x", "") },
	}
	for name, mint := range noClient {
		tok, err := mint()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if h := hdr(t, tok); h["alg"] != jwtkeys.MLDSA65 || h["kid"] != ml.KID {
			t.Errorf("%s: alg %v kid %v, want ML-DSA-65 under %s", name, h["alg"], h["kid"], ml.KID)
		}
	}
	api, err := svc.GenerateAccessToken(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ValidateToken(api); err != nil {
		t.Errorf("the platform refused its own default-algorithm access token: %v", err)
	}
	if svc.KeyID() != ml.KID {
		t.Errorf("KeyID = %q, want the ML-DSA key", svc.KeyID())
	}

	// A client's explicit choice overrides the platform default.
	rs, err := svc.GenerateAccessTokenWithScopeFor(p, nil, "clt_x", jwtkeys.RS256)
	if err != nil {
		t.Fatal(err)
	}
	if hdr(t, rs)["alg"] != jwtkeys.RS256 {
		t.Errorf("client set to RS256: alg %v", hdr(t, rs)["alg"])
	}

	field, err := svc.GenerateFieldAccessToken(FieldSubject{WorkerID: "fw_1", AppCode: "app", DeviceMode: "UNENROLLED", AuthTime: time.Now(), JKT: "j"})
	if err != nil {
		t.Fatal(err)
	}
	if hdr(t, field)["alg"] != jwtkeys.RS256 {
		t.Errorf("field token alg %v, want RS256", hdr(t, field)["alg"])
	}
	ca, err := svc.SignClientAssertion("sub", "https://login.example/token", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if hdr(t, ca)["alg"] != jwtkeys.RS256 {
		t.Errorf("client assertion alg %v, want RS256", hdr(t, ca)["alg"])
	}
	if got := svc.AccessTokenSigningAlgs(); !slices.Equal(got, []string{jwtkeys.MLDSA65, jwtkeys.RS256}) {
		t.Errorf("AccessTokenSigningAlgs = %v, want the default first", got)
	}
}

// A platform default with no signing key is never replaced by RS256.
func TestAccessTokenAlgPlatformDefaultFailsClosedWithoutKey(t *testing.T) {
	svc := accessAlgSvcDefault(t, false, jwtkeys.MLDSA65)
	if svc.CanSignAccessTokens() {
		t.Fatal("CanSignAccessTokens with no ML-DSA key")
	}
	p := principal.NewUser("u@example.com", principal.ScopeAnchor)
	for name, mint := range map[string]func() (string, error){
		"no client":              func() (string, error) { return svc.GenerateAccessToken(p) },
		"client with no setting": func() (string, error) { return svc.GenerateAccessTokenWithScopeFor(p, nil, "clt_x", "") },
	} {
		if tok, err := mint(); !errors.Is(err, ErrSigningAlgUnavailable) || tok != "" {
			t.Errorf("%s: tok=%q err=%v, want ErrSigningAlgUnavailable and no token", name, tok, err)
		}
	}
	// A client that asks for RS256 by name still gets it: the key exists.
	if tok, err := svc.GenerateAccessTokenWithScopeFor(p, nil, "clt_x", jwtkeys.RS256); err != nil || hdr(t, tok)["alg"] != jwtkeys.RS256 {
		t.Errorf("explicit RS256: %v", err)
	}
}

// Only RS256, EdDSA and ML-DSA-65 are platform defaults. HS256 has a key in a
// keyring, and must still never sign an access token.
func TestCheckAccessTokenAlg(t *testing.T) {
	for _, ok := range []string{"", jwtkeys.RS256, jwtkeys.EdDSA, jwtkeys.MLDSA65} {
		if err := CheckAccessTokenAlg(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{jwtkeys.HS256, "ML-DSA-44", "ML-DSA-87", "mldsa65", "eddsa", "ES256", "none"} {
		if err := CheckAccessTokenAlg(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	_, keys := newMultiAlg(t)
	cfg := DefaultConfig()
	cfg.AccessTokenAlg = jwtkeys.HS256
	hs := mustGen(t, jwtkeys.HS256)
	set := jwtkeys.NewStatic([]jwtkeys.Key{keys[jwtkeys.RS256], hs}, nil)
	if _, ok := set.Signing(jwtkeys.HS256); !ok {
		t.Fatal("the test needs a Set that can sign HS256")
	}
	svc := NewWithKeys(cfg, set, jwtkeys.RS256)
	tok, err := svc.GenerateAccessToken(anchorUser())
	if err != nil {
		t.Fatal(err)
	}
	if hdr(t, tok)["alg"] != jwtkeys.RS256 {
		t.Errorf("access token alg with AccessTokenAlg=HS256: %v, want RS256", hdr(t, tok)["alg"])
	}
}

// Per-client access_token_signed_response_alg only allows RS256 and ML-DSA-65:
// HS256 (session-cookie key), EdDSA, and any other alg are rejected even when
// signing keys for them are loaded in the keystore. Missing signing keys always
// return ErrSigningAlgUnavailable (even for the service's defaultAlg).
func TestAccessAlgForRejectsDisallowedAlgsAndMissingDefaultKey(t *testing.T) {
	_, keys := newMultiAlg(t)
	hs := mustGen(t, jwtkeys.HS256)
	set := jwtkeys.NewStatic([]jwtkeys.Key{
		keys[jwtkeys.RS256],
		keys[jwtkeys.EdDSA],
		keys[jwtkeys.MLDSA65],
		hs,
	}, nil)
	for _, alg := range []string{jwtkeys.RS256, jwtkeys.EdDSA, jwtkeys.MLDSA65, jwtkeys.HS256} {
		if _, ok := set.Signing(alg); !ok {
			t.Fatalf("test keystore missing %s signing key", alg)
		}
	}

	svc := NewWithKeys(DefaultConfig(), set, jwtkeys.RS256)
	p := anchorUser()

	for _, disallowed := range []string{jwtkeys.HS256, jwtkeys.EdDSA, "ES256", "none", "ML-DSA-87"} {
		tok, err := svc.GenerateAccessTokenWithScopeFor(p, nil, "clt_x", disallowed)
		if !errors.Is(err, ErrSigningAlgUnavailable) || tok != "" {
			t.Errorf("clientAlg=%q: tok=%q err=%v, want ErrSigningAlgUnavailable and no token", disallowed, tok, err)
		}
	}

	for _, allowed := range []string{jwtkeys.RS256, jwtkeys.MLDSA65} {
		tok, err := svc.GenerateAccessTokenWithScopeFor(p, nil, "clt_x", allowed)
		if err != nil {
			t.Fatalf("clientAlg=%q: unexpected error: %v", allowed, err)
		}
		if got := hdr(t, tok)["alg"]; got != allowed {
			t.Errorf("clientAlg=%q: alg=%v, want %s", allowed, got, allowed)
		}
	}

	// Secret-only (HS256) service also rejects explicit HS256 clientAlg.
	hsSvc := NewWithKeys(DefaultConfig(), jwtkeys.NewStatic([]jwtkeys.Key{hs}, nil), jwtkeys.HS256)
	if tok, err := hsSvc.GenerateAccessTokenWithScopeFor(p, nil, "clt_x", jwtkeys.HS256); !errors.Is(err, ErrSigningAlgUnavailable) || tok != "" {
		t.Errorf("HS256 service with clientAlg=HS256: tok=%q err=%v, want ErrSigningAlgUnavailable", tok, err)
	}

	// Empty keystore with defaultAlg=RS256 must return ErrSigningAlgUnavailable
	// (not jwtkeys.ErrNoSigningKey) when clientAlg == s.defaultAlg.
	emptySvc := NewWithKeys(DefaultConfig(), jwtkeys.NewStatic(nil, nil), jwtkeys.RS256)
	for _, clientAlg := range []string{"", jwtkeys.RS256} {
		tok, err := emptySvc.GenerateAccessTokenWithScopeFor(p, nil, "clt_x", clientAlg)
		if !errors.Is(err, ErrSigningAlgUnavailable) || tok != "" {
			t.Errorf("empty keystore clientAlg=%q: tok=%q err=%v, want ErrSigningAlgUnavailable", clientAlg, tok, err)
		}
	}
}
