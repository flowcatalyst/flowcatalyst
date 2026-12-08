package oauthapi

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lestrrat-go/jwx/v4/jwk"
	"github.com/lestrrat-go/jwx/v4/jwt"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/authservice"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal"
)

func mldsaState(t *testing.T) *State {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	mldsaPEM, err := authservice.GenerateMLDSAPrivateKeyPEM()
	if err != nil {
		t.Fatal(err)
	}
	svc, err := authservice.New(authservice.Config{
		Issuer:             "https://fc.example",
		Audience:           "https://fc.example",
		RSAPrivateKeyPEM:   string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})),
		MLDSAPrivateKeyPEM: string(mldsaPEM),
	})
	if err != nil {
		t.Fatal(err)
	}
	return &State{Auth: svc, BaseURL: "https://fc.example"}
}

func TestOpenIDConfigurationAdvertisesMLDSA(t *testing.T) {
	s := mldsaState(t)
	rec := httptest.NewRecorder()
	s.OpenIDConfiguration(rec, httptest.NewRequest("GET", "/.well-known/openid-configuration", nil))
	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	algs, _ := doc["id_token_signing_alg_values_supported"].([]any)
	if len(algs) != 2 || algs[0] != "RS256" || algs[1] != "ML-DSA-65" {
		t.Errorf("id_token_signing_alg_values_supported = %v, want [RS256 ML-DSA-65]", algs)
	}
}

// An independent JOSE implementation (jwx, which the Go SDK verifies with)
// must verify an ML-DSA-65 ID token against the served JWKS: proof the AKP key
// and the JWS match RFC 9964 as someone else implemented it, not just as we read it.
func TestMLDSAIDTokenVerifiesWithJWXAgainstServedJWKS(t *testing.T) {
	s := mldsaState(t)
	rec := httptest.NewRecorder()
	s.JWKS(rec, httptest.NewRequest("GET", "/.well-known/jwks.json", nil))
	set, err := jwk.Parse(rec.Body.Bytes())
	if err != nil {
		t.Fatalf("jwx could not parse our JWKS: %v\n%s", err, rec.Body.String())
	}
	if set.Len() != 2 {
		t.Fatalf("JWKS has %d keys, want RSA + AKP", set.Len())
	}

	p := principal.NewUser("rp-user@example.com", principal.ScopeAnchor)
	for _, alg := range []string{"ML-DSA-65", ""} {
		tok, err := s.Auth.GenerateIDTokenWithRoles(p, "clt_rp", nil, nil, time.Time{}, alg)
		if err != nil {
			t.Fatalf("mint %q: %v", alg, err)
		}
		if _, err := jwt.ParseString(tok, jwt.WithKeySet(set), jwt.WithIssuer("https://fc.example"), jwt.WithAudience("clt_rp")); err != nil {
			t.Errorf("jwx refused our %q ID token: %v", alg, err)
		}
	}
}

// The client's id_token_signed_response_alg reaches the minted token, scoped
// client or not, and a client set to ML-DSA-65 on a server without the key
// gets an error rather than an RS256 token.
func TestMintIDTokenHonoursClientAlg(t *testing.T) {
	s := mldsaState(t)
	p := principal.NewUser("u@example.com", principal.ScopeClient)
	for name, client := range map[string]*auth.OAuthClient{
		"unscoped": {ClientID: "clt_rp", IDTokenSignedResponseAlg: auth.IDTokenAlgMLDSA65},
		"default":  {ClientID: "clt_rp"},
	} {
		t.Run(name, func(t *testing.T) {
			tok, err := s.mintIDToken(context.Background(), p, client.ClientID, client, nil, time.Time{})
			if err != nil {
				t.Fatal(err)
			}
			want := client.IDTokenSignedResponseAlg
			if want == "" {
				want = "RS256"
			}
			hdr, _ := base64.RawURLEncoding.DecodeString(strings.SplitN(tok, ".", 2)[0])
			if !strings.Contains(string(hdr), `"alg":"`+want+`"`) {
				t.Errorf("header %s, want alg %s", hdr, want)
			}
		})
	}

	plain := testState(t)
	_, err := plain.mintIDToken(context.Background(), p, "clt_rp", &auth.OAuthClient{ClientID: "clt_rp", IDTokenSignedResponseAlg: auth.IDTokenAlgMLDSA65}, nil, time.Time{})
	if !errors.Is(err, authservice.ErrSigningAlgUnavailable) {
		t.Fatalf("err = %v, want ErrSigningAlgUnavailable", err)
	}
}

// Discovery names the access-token algorithms the server can sign: RS256, plus
// ML-DSA-65 only when the keyring holds a key for it. EdDSA is not offered.
func TestOpenIDConfigurationAdvertisesAccessTokenAlgs(t *testing.T) {
	for name, tc := range map[string]struct {
		s    *State
		want []any
	}{
		"with an ML-DSA key": {mldsaState(t), []any{"RS256", "ML-DSA-65"}},
		"RS256 only":         {testState(t), []any{"RS256"}},
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			tc.s.OpenIDConfiguration(rec, httptest.NewRequest("GET", "/.well-known/openid-configuration", nil))
			var doc map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
				t.Fatal(err)
			}
			got, _ := doc["access_token_signing_alg_values_supported"].([]any)
			if len(got) != len(tc.want) {
				t.Fatalf("access_token_signing_alg_values_supported = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("access_token_signing_alg_values_supported = %v, want %v", got, tc.want)
				}
			}
		})
	}
}
