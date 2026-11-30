package server

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

// LoadSigningKeyOrEphemeral returns the PEM-encoded RSA private key for
// JWT signing. Resolution order:
//
//  1. cfg.JWTSigningKeyPath — read from disk if set.
//  2. Inline PEM from env: FLOWCATALYST_JWT_PRIVATE_KEY (the name the
//     deploy IaC uses — load-bearing for drop-in token parity)
//     or FC_JWT_SIGNING_KEY_PEM (the Go-native alias).
//  3. Otherwise, generate an ephemeral 2048-bit RSA key and log a warning.
//     Ephemeral keys are fine for dev / first-boot smoke tests but lose every
//     token's signature on restart AND differ per instance (so a multi-replica
//     service rejects each other's tokens). Production must supply (1) or (2).
func LoadSigningKeyOrEphemeral(path string) []byte {
	if path != "" {
		b, err := os.ReadFile(path)
		if err == nil {
			return b
		}
		slog.Warn("FC_JWT_SIGNING_KEY_PATH unreadable, falling back", "err", err)
	}
	// FLOWCATALYST_JWT_PRIVATE_KEY first: it's the deployed signing key,
	// so reading it keeps RS256 tokens validating against the same
	// keypair (and stops the silent ephemeral-key fallback that mints tokens
	// no other replica can verify).
	for _, env := range []string{"FLOWCATALYST_JWT_PRIVATE_KEY", "FC_JWT_SIGNING_KEY_PEM"} {
		if pemStr := os.Getenv(env); pemStr != "" {
			return []byte(NormalizePEM(pemStr))
		}
	}
	slog.Warn("no JWT signing key configured — generating ephemeral RSA key (tokens won't survive restart)")
	return generateRSAPEM()
}

// SigningKeyConfigured reports whether LoadSigningKeyOrEphemeral would find a configured key (a
// readable key file, or an inline PEM in the environment) rather than generate an ephemeral one.
func SigningKeyConfigured(path string) bool {
	if path != "" {
		if b, err := os.ReadFile(path); err == nil && len(b) > 0 { //nolint:gosec // G703: the operator's own configured key path
			return true
		}
	}
	for _, env := range []string{"FLOWCATALYST_JWT_PRIVATE_KEY", "FC_JWT_SIGNING_KEY_PEM"} {
		if os.Getenv(env) != "" {
			return true
		}
	}
	return false
}

// NormalizePEM repairs the common ways a PEM key gets mangled when carried in
// an environment variable (AWS SSM / Secrets Manager → ECS task def):
//
//   - literal "\n" (and "\r\n") escape sequences instead of real newlines —
//     the value was stored as a single-line / JSON-escaped string, so
//     encoding/pem can't find the BEGIN/END block;
//   - surrounding double quotes;
//   - the whole PEM base64-encoded.
//
// A value that is already a clean PEM passes through unchanged.
func NormalizePEM(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, `"`)
	if strings.Contains(s, `\n`) {
		s = strings.ReplaceAll(s, `\r\n`, "\n")
		s = strings.ReplaceAll(s, `\n`, "\n")
	}
	if !strings.Contains(s, "-----BEGIN") {
		if decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s)); err == nil &&
			strings.Contains(string(decoded), "-----BEGIN") {
			return string(decoded)
		}
	}
	return s
}

// EnsureSigningKeyFile guarantees a PEM-encoded RSA private key exists
// at path. If the file is absent (or empty), generate one and write it
// with 0600. Used by fcdev so tokens survive restarts without forcing
// engineers to manage a keyring locally. Returns the path that the
// caller should set FC_JWT_SIGNING_KEY_PATH to.
func EnsureSigningKeyFile(path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("signing key path is empty")
	}
	if st, err := os.Stat(path); err == nil && st.Size() > 0 {
		return path, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", fmt.Errorf("create signing key dir: %w", err)
	}
	pemBytes := generateRSAPEM()
	if err := os.WriteFile(path, pemBytes, 0o600); err != nil {
		return "", fmt.Errorf("write signing key: %w", err)
	}
	slog.Info("generated persistent JWT signing key", "path", path)
	return path, nil
}

// generateRSAPEM mints a fresh 2048-bit RSA private key in PKCS#1 PEM.
// Used by both the ephemeral fallback and the dev key-file generator.
func generateRSAPEM() []byte {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic("rsa generate: " + err.Error())
	}
	der := x509.MarshalPKCS1PrivateKey(key)
	return pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: der})
}

// LoadMLDSAKey returns the PEM ML-DSA-65 private key that signs the ID tokens
// of OAuth clients set to ML-DSA-65, or "" when none is configured (the
// feature is then off: discovery advertises RS256 only). Resolution order:
//
//  1. path (FC_JWT_MLDSA_KEY_PATH) — read from disk if set;
//  2. inline PEM: FLOWCATALYST_JWT_MLDSA_PRIVATE_KEY, then FC_JWT_MLDSA_KEY_PEM.
//
// With the keyring (FC_JWT_KEY_STORE=database, the default) the keyring
// generates its own ML-DSA key and a configured one is only adopted at
// bootstrap. There is deliberately no ephemeral fallback: a per-replica key
// would make each replica's ID tokens unverifiable against the others' JWKS.
// The key is a PKCS#8 "PRIVATE KEY" holding the 32-byte seed (OpenSSL 3.5+:
// `openssl genpkey -algorithm ML-DSA-65 -provparam ml-dsa.output_formats=seed-only`).
func LoadMLDSAKey(path string) string {
	if path != "" {
		b, err := os.ReadFile(path) //nolint:gosec // G304: the operator's own configured key path
		if err == nil {
			return string(b)
		}
		slog.Warn("FC_JWT_MLDSA_KEY_PATH unreadable, trying inline env", "err", err)
	}
	for _, env := range []string{"FLOWCATALYST_JWT_MLDSA_PRIVATE_KEY", "FC_JWT_MLDSA_KEY_PEM"} {
		if pemStr := os.Getenv(env); pemStr != "" {
			return NormalizePEM(pemStr)
		}
	}
	return ""
}
