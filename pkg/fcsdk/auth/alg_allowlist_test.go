package auth_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/lestrrat-go/jwx/v4/jwa"
	"github.com/lestrrat-go/jwx/v4/jwk"
	"github.com/lestrrat-go/jwx/v4/jwt"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/go-sdk/auth"
)

// A key set holding keys for RS256, ES256, EdDSA and an oct key: only the
// RS256 and EdDSA tokens verify; ES256, PS256 and HS256 tokens signed by keys
// that ARE in the set are refused by the algorithm allow-list.
func TestTokenValidatorAlgorithmAllowList(t *testing.T) {
	rsaRaw, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	ecRaw, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	_, edRaw, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	secret := []byte("0123456789abcdef0123456789abcdef-hmac-secret")

	mk := func(raw any, kid string, alg jwa.SignatureAlgorithm) jwk.Key {
		k, err := jwk.Import[jwk.Key](raw)
		require.NoError(t, err)
		require.NoError(t, k.Set(jwk.KeyIDKey, kid))
		require.NoError(t, k.Set(jwk.AlgorithmKey, alg))
		return k
	}
	type tc struct {
		kid  string
		alg  jwa.SignatureAlgorithm
		priv jwk.Key
		ok   bool
	}
	cases := []tc{
		{"rs", jwa.RS256(), mk(rsaRaw, "rs", jwa.RS256()), true},
		{"ed", jwa.EdDSA(), mk(edRaw, "ed", jwa.EdDSA()), true},
		{"es", jwa.ES256(), mk(ecRaw, "es", jwa.ES256()), false},
		{"ps", jwa.PS256(), mk(rsaRaw, "ps", jwa.PS256()), false},
		{"hs", jwa.HS256(), mk(secret, "hs", jwa.HS256()), false},
	}
	set := jwk.NewSet()
	for _, c := range cases {
		pub, err := c.priv.PublicKey()
		if err != nil { // symmetric key: published as-is (worst case)
			pub = c.priv
		}
		require.NoError(t, set.AddKey(pub))
	}
	var issuer string
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": issuer, "jwks_uri": issuer + "/jwks"})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		b, _ := json.Marshal(set)
		_, _ = w.Write(b)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	issuer = srv.URL

	v := auth.NewTokenValidator(auth.TokenValidatorConfig{IssuerURL: issuer, Audience: "app"})
	for _, c := range cases {
		t.Run(c.kid, func(t *testing.T) {
			tok := jwt.New()
			require.NoError(t, tok.Set(jwt.IssuerKey, issuer))
			require.NoError(t, tok.Set(jwt.AudienceKey, "app"))
			require.NoError(t, tok.Set(jwt.SubjectKey, "prn_x"))
			require.NoError(t, tok.Set(jwt.ExpirationKey, time.Now().Add(time.Hour)))
			signed, err := jwt.Sign(tok, jwt.WithKey(c.alg, c.priv))
			require.NoError(t, err)
			_, err = v.Validate(context.Background(), string(signed))
			if c.ok {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.True(t, errors.Is(err, auth.ErrInvalidToken))
			assert.Contains(t, err.Error(), "is not accepted")
		})
	}
}
