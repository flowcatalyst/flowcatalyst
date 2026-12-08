package server

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/authservice"
)

func mldsaKeyFile(t *testing.T) string {
	t.Helper()
	pem, err := authservice.GenerateMLDSAPrivateKeyPEM()
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "mldsa.pem")
	require.NoError(t, os.WriteFile(path, pem, 0o600))
	return path
}

func mldsaConfigCfg(t *testing.T) EnvCfg {
	t.Helper()
	t.Setenv("FLOWCATALYST_APP_KEY", "")
	t.Setenv("FC_JWT_KEY_STORE", KeyStoreConfig)
	for _, v := range []string{"FLOWCATALYST_JWT_MLDSA_PRIVATE_KEY", "FC_JWT_MLDSA_KEY_PEM", "FC_JWT_MLDSA_KEY_PATH"} {
		t.Setenv(v, "")
	}
	return EnvCfg{JWTIssuer: "https://fc.example", AccessTokenTTLSecs: 900, SessionTTLSecs: 3600, RefreshTokenTTLSecs: 3600}
}

// FC_JWT_ACCESS_TOKEN_ALG=ML-DSA-65 needs the switch, whatever key is configured.
func TestMLDSAAccessTokenAlgNeedsTheSwitch(t *testing.T) {
	cfg := mldsaConfigCfg(t)
	cfg.JWTMLDSAKeyPath = mldsaKeyFile(t)
	cfg.JWTAccessTokenAlg = "ML-DSA-65"

	_, _, _, err := newAuthCore(cfg, nil, nil, nil, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "FC_JWT_ACCESS_TOKEN_ALG=ML-DSA-65 needs FC_JWT_MLDSA_ENABLED=true")

	cfg.JWTMLDSAEnabled = true
	_, svc, _, err := newAuthCore(cfg, nil, nil, nil, false)
	require.NoError(t, err)
	assert.Equal(t, "ML-DSA-65", svc.AccessTokenSigningAlgs()[0])
}

// Configuration keys: a configured ML-DSA key is ignored with the switch off
// (one warning, no ML-DSA in discovery) and loaded with it on.
func TestMLDSAConfiguredKeyIgnoredWhileOff(t *testing.T) {
	cfg := mldsaConfigCfg(t)
	cfg.JWTMLDSAKeyPath = mldsaKeyFile(t)

	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	_, svc, _, err := newAuthCore(cfg, nil, nil, nil, false)
	require.NoError(t, err)
	assert.NotContains(t, svc.IDTokenSigningAlgs(), "ML-DSA-65")
	assert.NotContains(t, svc.AccessTokenSigningAlgs(), "ML-DSA-65")
	assert.Equal(t, 1, strings.Count(buf.String(), "FC_JWT_MLDSA_ENABLED"), "one warning: %s", buf.String())

	buf.Reset()
	cfg.JWTMLDSAEnabled = true
	_, svc, _, err = newAuthCore(cfg, nil, nil, nil, false)
	require.NoError(t, err)
	assert.Contains(t, svc.IDTokenSigningAlgs(), "ML-DSA-65")
	assert.Contains(t, svc.AccessTokenSigningAlgs(), "ML-DSA-65")
	assert.NotContains(t, buf.String(), "FC_JWT_MLDSA_ENABLED", "no warning with the switch on")
}

func TestMLDSASwitchIsReadFromTheEnvironment(t *testing.T) {
	t.Setenv("FC_JWT_MLDSA_ENABLED", "")
	assert.False(t, LoadEnv().JWTMLDSAEnabled)
	t.Setenv("FC_JWT_MLDSA_ENABLED", "true")
	assert.True(t, LoadEnv().JWTMLDSAEnabled)
}
