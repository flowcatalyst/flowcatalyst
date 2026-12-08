package server

import (
	"os"
	"strings"
	"testing"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/authservice"
)

// FC_JWT_ACCESS_TOKEN_ALG is checked at startup: a value that is not RS256,
// EdDSA or ML-DSA-65 stops the process instead of quietly meaning RS256.
func TestAccessTokenAlgSettingIsCheckedAtStartup(t *testing.T) {
	t.Setenv("FLOWCATALYST_APP_KEY", "")
	t.Setenv("FC_JWT_KEY_STORE", KeyStoreConfig)
	for _, bad := range []string{"HS256", "mldsa65", "ML-DSA-44", "eddsa"} {
		_, _, _, err := newAuthCore(EnvCfg{JWTIssuer: "https://fc.example", JWTAccessTokenAlg: bad}, nil, nil, nil, false)
		if err == nil || !strings.Contains(err.Error(), "FC_JWT_ACCESS_TOKEN_ALG") {
			t.Errorf("%q: err = %v, want a startup error naming FC_JWT_ACCESS_TOKEN_ALG", bad, err)
		}
	}
}

// With configuration keys the key set is fixed, so a platform default that no
// configured key can sign stops startup; with the key present it starts.
func TestAccessTokenAlgDefaultNeedsAKeyWithConfigurationKeys(t *testing.T) {
	t.Setenv("FLOWCATALYST_APP_KEY", "")
	t.Setenv("FC_JWT_KEY_STORE", KeyStoreConfig)
	for _, v := range []string{"FLOWCATALYST_JWT_MLDSA_PRIVATE_KEY", "FC_JWT_MLDSA_KEY_PEM", "FC_JWT_MLDSA_KEY_PATH"} {
		t.Setenv(v, "")
	}
	cfg := EnvCfg{JWTIssuer: "https://fc.example", AccessTokenTTLSecs: 900, SessionTTLSecs: 3600, RefreshTokenTTLSecs: 3600, JWTMLDSAEnabled: true}

	for _, alg := range []string{"", "RS256"} {
		cfg.JWTAccessTokenAlg = alg
		if _, _, _, err := newAuthCore(cfg, nil, nil, nil, false); err != nil {
			t.Fatalf("%q with an RSA key only: %v", alg, err)
		}
	}
	for _, alg := range []string{"ML-DSA-65", "EdDSA"} {
		cfg.JWTAccessTokenAlg = alg
		_, _, _, err := newAuthCore(cfg, nil, nil, nil, false)
		if err == nil || !strings.Contains(err.Error(), "FC_JWT_ACCESS_TOKEN_ALG="+alg) {
			t.Errorf("%s with an RSA key only: err = %v, want a startup error", alg, err)
		}
	}

	pem, err := authservice.GenerateMLDSAPrivateKeyPEM()
	if err != nil {
		t.Fatal(err)
	}
	path := t.TempDir() + "/mldsa.pem"
	if err := os.WriteFile(path, pem, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.JWTAccessTokenAlg = "ML-DSA-65"
	cfg.JWTMLDSAKeyPath = path
	_, svc, _, err := newAuthCore(cfg, nil, nil, nil, false)
	if err != nil {
		t.Fatalf("ML-DSA-65 with an ML-DSA key configured: %v", err)
	}
	if got := svc.AccessTokenSigningAlgs(); len(got) == 0 || got[0] != "ML-DSA-65" {
		t.Errorf("AccessTokenSigningAlgs = %v, want ML-DSA-65 first", got)
	}
}
