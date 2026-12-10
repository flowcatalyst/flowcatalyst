package filesign

import (
	"crypto/rand"
	"crypto/rsa"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewJWKSFetcher_UsesUTCClock(t *testing.T) {
	t.Parallel()
	f := NewJWKSFetcher("https://example.test/.well-known/file-signing-keys.json", nil)
	assert.Equal(t, time.UTC, f.now().Location())
}

func TestJWKSFetcher_RejectsHTTPWithDefaultClient(t *testing.T) {
	t.Parallel()
	hit := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = true
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	f := NewJWKSFetcher(srv.URL, nil)
	_, err := f.Key(t.Context(), "ed-1")
	require.Error(t, err)
	assert.Equal(t, ReasonKeyUnavailable, ReasonOf(err))
	assert.Contains(t, err.Error(), "https")
	assert.False(t, hit, "default client must reject http:// before issuing any network request")
}

func TestJWKSFetcher_AllowsHTTPWithCustomClient(t *testing.T) {
	t.Parallel()
	sk, err := GenerateEd25519Key("ed-1")
	require.NoError(t, err)
	ks, err := KeySetFromSigners(sk)
	require.NoError(t, err)

	srv := httptest.NewServer(ServeKeysHandler(ks))
	defer srv.Close()

	f := NewJWKSFetcher(srv.URL, srv.Client())
	pub, err := f.Key(t.Context(), "ed-1")
	require.NoError(t, err)
	require.NotNil(t, pub)
	assert.Equal(t, "ed-1", pub.KID)
}

func TestJWKSFetcher_DefaultClientRefusesRedirects(t *testing.T) {
	t.Parallel()
	targetHit := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHit = true
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	redirector := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer redirector.Close()

	// Construct default fetcher, then swap only Transport to trust the test TLS cert
	// while preserving the default CheckRedirect policy.
	f := NewJWKSFetcher(redirector.URL, nil)
	f.client.Transport = redirector.Client().Transport

	_, err := f.Key(t.Context(), "ed-1")
	require.Error(t, err)
	assert.Equal(t, ReasonKeyUnavailable, ReasonOf(err))
	assert.Contains(t, err.Error(), "redirect")
	assert.False(t, targetHit, "redirect target must never be requested")
}

func TestParseJWK_RSAExponentValidation(t *testing.T) {
	t.Parallel()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	nB64 := encodeB64(priv.N.Bytes())

	tests := []struct {
		name    string
		e       int64
		wantErr bool
	}{
		{name: "e=0_rejected", e: 0, wantErr: true},
		{name: "e=1_rejected", e: 1, wantErr: true},
		{name: "e=2_even_rejected", e: 2, wantErr: true},
		{name: "e=4_even_rejected", e: 4, wantErr: true},
		{name: "e=65536_even_rejected", e: 65536, wantErr: true},
		{name: "e=3_odd_accepted", e: 3, wantErr: false},
		{name: "e=65537_odd_accepted", e: 65537, wantErr: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var eBytes []byte
			if tc.e == 0 {
				eBytes = []byte{0}
			} else {
				eBytes = big.NewInt(tc.e).Bytes()
			}
			jwk := map[string]any{
				"kty": "RSA",
				"use": "sig",
				"alg": AlgRS256,
				"kid": "rsa-test",
				"n":   nB64,
				"e":   encodeB64(eBytes),
			}
			pub, err := ParseJWK(jwk)
			if tc.wantErr {
				require.Error(t, err)
				assert.Nil(t, pub)
			} else {
				require.NoError(t, err)
				require.NotNil(t, pub)
				assert.Equal(t, int(tc.e), pub.rsa.E)
			}
		})
	}
}
