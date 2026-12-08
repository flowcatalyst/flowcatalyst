package auth_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/go-sdk/auth"
)

// The shared ML-DSA-65 / RS256 access-token vector (same file every SDK reads).
type mldsaVector struct {
	Issuer string          `json:"issuer"`
	Now    string          `json:"now"`
	JWKS   json.RawMessage `json:"jwks"`
	Cases  []struct {
		Name   string `json:"name"`
		Token  string `json:"token"`
		Expect string `json:"expect"`
	} `json:"cases"`
}

type rewriteTransport struct{ h http.Handler }

func (r rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	return rec.Result(), nil
}

func TestAccessTokenSharedMLDSAVector(t *testing.T) {
	// The file lives in the platform repository; the split go-sdk repository
	// does not have it, and the test skips.
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "clients", "rust-sdk", "tests", "fixtures", "wire", "mldsa-token.json"))
	if errors.Is(err, os.ErrNotExist) {
		t.Skip("shared ML-DSA vector not present (standalone checkout)")
	}
	require.NoError(t, err)
	var vec mldsaVector
	require.NoError(t, json.Unmarshal(raw, &vec))
	now, err := time.Parse(time.RFC3339, vec.Now)
	require.NoError(t, err)

	jwks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(vec.JWKS) }))
	t.Cleanup(jwks.Close)
	disco := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": vec.Issuer, "jwks_uri": jwks.URL})
	})
	v := auth.NewTokenValidator(auth.TokenValidatorConfig{
		IssuerURL:  vec.Issuer,
		Audience:   vec.Issuer,
		HTTPClient: &http.Client{Transport: rewriteTransport{disco}},
		Now:        func() time.Time { return now },
	})

	require.Len(t, vec.Cases, 9)
	for _, c := range vec.Cases {
		t.Run(c.Name, func(t *testing.T) {
			_, err := v.Validate(context.Background(), c.Token)
			if c.Expect == "valid" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			if c.Expect == "expired" {
				assert.True(t, errors.Is(err, auth.ErrTokenExpired), err.Error())
			} else {
				assert.True(t, errors.Is(err, auth.ErrInvalidToken), err.Error())
			}
		})
	}
}
