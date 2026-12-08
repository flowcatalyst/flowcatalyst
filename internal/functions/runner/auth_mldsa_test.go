package runner

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/functions/control"
	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/authservice"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal"
)

// A platform that publishes an ML-DSA-65 key beside RS256, as platformIssuer does for RS256 alone.
func platformIssuerMLDSA(t *testing.T) (*authservice.AuthService, string) {
	t.Helper()
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	mldsaPEM, err := authservice.GenerateMLDSAPrivateKeyPEM()
	if err != nil {
		t.Fatal(err)
	}
	svc, err := authservice.New(authservice.Config{
		Issuer: srv.URL, Audience: "fc-test",
		RSAPrivateKeyPEM:   string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})),
		MLDSAPrivateKeyPEM: string(mldsaPEM),
	})
	if err != nil {
		t.Fatal(err)
	}
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"issuer": srv.URL, "jwks_uri": srv.URL + "/.well-known/jwks.json"})
	})
	mux.HandleFunc("/.well-known/jwks.json", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": svc.AllJWKSKeys()})
	})
	return svc, srv.URL
}

// The function runner's bearer path (the Go SDK's JWKS validator) accepts an
// ML-DSA-65 access token of a client set to it, over a bearer long enough to
// pass every size limit on the way, and still refuses the other token classes.
func TestJWKSVerifier_MLDSAAccessTokenIsABearer(t *testing.T) {
	svc, issuer := platformIssuerMLDSA(t)
	j := &jwksVerifier{}
	j.configure(control.TokenAuth{Issuer: issuer, Audience: "fc-test"})
	verify := func(tok string) error {
		_, err := j.Verify(context.Background(), "Bearer "+tok)
		return err
	}
	p := principal.NewUser("alice@example.com", principal.ScopeAnchor)
	p.ID = ids.PrincipalID("prn_0ALICE000000")

	at, err := svc.GenerateAccessTokenWithScopeFor(p, []string{"platform:iam:role:view"}, "clt_x", "ML-DSA-65")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(headerOf(t, at), `"alg":"ML-DSA-65"`) || len(at) < 4500 {
		t.Fatalf("expected an ML-DSA-65 token of about 5 KB, got %d bytes, header %s", len(at), headerOf(t, at))
	}
	if err := verify(at); err != nil {
		t.Errorf("an ML-DSA-65 access token must be accepted: %v", err)
	}

	idTok, err := svc.GenerateIDTokenWithRoles(p, "clt_rp", nil, nil, time.Time{}, "ML-DSA-65")
	if err != nil {
		t.Fatal(err)
	}
	if err := verify(idTok); err == nil {
		t.Error("an ML-DSA-65 ID token must not be an API bearer")
	}

	field, err := svc.GenerateFieldAccessToken(authservice.FieldSubject{
		WorkerID: "fw_1", AppCode: "fc-test", DeviceMode: "UNENROLLED", AuthTime: time.Now(), JKT: "jkt",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := verify(field); err == nil {
		t.Error("a field access token must not be an API bearer")
	}
}

func headerOf(t *testing.T, tok string) string {
	t.Helper()
	seg, _, _ := strings.Cut(tok, ".")
	b, err := base64URLDecode(seg)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func base64URLDecode(s string) ([]byte, error) { return base64.RawURLEncoding.DecodeString(s) }
