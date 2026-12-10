package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFCDevFileSign_HybridZipAndDetachedRoundTrip(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	run := func(args ...string) string {
		t.Helper()
		cmd := newFileSignCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("filesign %v failed: %v\n%s", args, err, out.String())
		}
		return out.String()
	}

	// 1. Generate both classical Ed25519 and post-quantum ML-DSA-65 keys.
	run("keygen", "--alg", "ed25519", "--kid", "ed-1", "--out", dir)
	run("keygen", "--alg", "ml-dsa-65", "--kid", "pq-1", "--out", dir)

	f1 := filepath.Join(dir, "invoices.csv")
	f2 := filepath.Join(dir, "summary.json")
	if err := os.WriteFile(f1, []byte("id,amt\n1,100\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte(`{"count":1}`), 0o600); err != nil {
		t.Fatal(err)
	}

	edKey := filepath.Join(dir, "ed-1.key.pem")
	pqKey := filepath.Join(dir, "pq-1.key.pem")
	jwksPair := filepath.Join(dir, "ed-1.jwks.json") + "," + filepath.Join(dir, "pq-1.jwks.json")

	// 2. Hybrid signed multi-file ZIP bundle.
	zipPath := filepath.Join(dir, "export.zip")
	run("sign", "--key", "ed-1="+edKey, "--key", "pq-1="+pqKey,
		"--issuer", "https://cli.example.test", "--client", "clt_CLI", "--purpose", "export.invoices",
		"--zip", zipPath, f1, f2)

	out := run("verify", "--jwks", jwksPair, "--policy", "hybrid",
		"--issuer", "https://cli.example.test", "--client", "clt_CLI", "--purpose", "export.invoices",
		"--zip", zipPath)
	if !strings.Contains(out, "hybrid=true") || !strings.Contains(out, "files=2") {
		t.Fatalf("unexpected verify output: %s", out)
	}

	// 3. Classical-only detached sidecar.
	sigPath := filepath.Join(dir, "invoices.csv.fcsig.json")
	run("sign", "--key", "ed-1="+edKey, "--issuer", "https://cli.example.test", "--out", sigPath, f1)
	out2 := run("verify", "--jwks", filepath.Join(dir, "ed-1.jwks.json"), "--sig", sigPath, f1)
	if !strings.Contains(out2, "hybrid=false") {
		t.Fatalf("unexpected detached verify output: %s", out2)
	}
}

func runFCDevFileSign(args ...string) (string, error) {
	cmd := newFileSignCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestFCDevFileSign_KeygenRefusesOverwriteWithoutForce(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	_, err := runFCDevFileSign("keygen", "--alg", "ed25519", "--kid", "k1", "--out", dir)
	require.NoError(t, err)

	privPath := filepath.Join(dir, "k1.key.pem")
	origPEM, err := os.ReadFile(privPath)
	require.NoError(t, err)

	// Re-running without --force must fail and leave existing private key untouched.
	_, err = runFCDevFileSign("keygen", "--alg", "ed25519", "--kid", "k1", "--out", dir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--force")

	afterRefusal, err := os.ReadFile(privPath)
	require.NoError(t, err)
	assert.Equal(t, origPEM, afterRefusal)

	// Loosen permissions to verify --force restores 0o600.
	if runtime.GOOS != "windows" {
		require.NoError(t, os.Chmod(privPath, 0o644))
	}

	// Re-running with --force overwrites the key and enforces 0o600 permissions.
	_, err = runFCDevFileSign("keygen", "--alg", "ed25519", "--kid", "k1", "--out", dir, "--force")
	require.NoError(t, err)

	newPEM, err := os.ReadFile(privPath)
	require.NoError(t, err)
	assert.NotEqual(t, origPEM, newPEM)

	if runtime.GOOS != "windows" {
		st, err := os.Stat(privPath)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), st.Mode().Perm())
	}
}

func TestFCDevFileSign_VerifySingleFileAgainstMultiFileManifest(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	_, err := runFCDevFileSign("keygen", "--alg", "ed25519", "--kid", "ed-multi", "--out", dir)
	require.NoError(t, err)

	f1 := filepath.Join(dir, "invoices.csv")
	f2 := filepath.Join(dir, "summary.json")
	require.NoError(t, os.WriteFile(f1, []byte("id,amt\n1,100\n"), 0o600))
	require.NoError(t, os.WriteFile(f2, []byte(`{"count":1}`), 0o600))

	sigPath := filepath.Join(dir, "bundle.fcsig.json")
	_, err = runFCDevFileSign("sign",
		"--key", filepath.Join(dir, "ed-multi.key.pem"),
		"--issuer", "https://cli.example.test",
		"--out", sigPath,
		f1, f2,
	)
	require.NoError(t, err)

	// Verifying a single file against a 2-file detached manifest must match by basename.
	out, err := runFCDevFileSign("verify",
		"--jwks", filepath.Join(dir, "ed-multi.jwks.json"),
		"--sig", sigPath,
		f2,
	)
	require.NoError(t, err)
	assert.Contains(t, out, "OK issuer=https://cli.example.test files=2")

	// Tampering with the verified file must fail verification.
	require.NoError(t, os.WriteFile(f2, []byte(`{"count":999}`), 0o600))
	_, err = runFCDevFileSign("verify",
		"--jwks", filepath.Join(dir, "ed-multi.jwks.json"),
		"--sig", sigPath,
		f2,
	)
	require.Error(t, err)
}

func TestFCDevFileSign_LoadSigningKeysWithEqualsInPath(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "env=prod")
	require.NoError(t, os.MkdirAll(dir, 0o700))

	_, err := runFCDevFileSign("keygen", "--alg", "ed25519", "--kid", "prod-key", "--out", dir)
	require.NoError(t, err)

	keyPath := filepath.Join(dir, "prod-key.key.pem")
	require.Contains(t, keyPath, "=")

	// Bare path containing '=' must NOT be split on '='.
	keys, err := loadSigningKeys([]string{keyPath})
	require.NoError(t, err)
	require.Len(t, keys, 1)
	assert.Equal(t, "prod-key", keys[0].KID)

	// Explicit kid=<path containing '='> must still parse kid and full path.
	keys2, err := loadSigningKeys([]string{"override-kid=" + keyPath})
	require.NoError(t, err)
	require.Len(t, keys2, 1)
	assert.Equal(t, "override-kid", keys2[0].KID)
}

func TestFCDevFileSign_VerifyPGPHasAllowLegacySHA1Flag(t *testing.T) {
	t.Parallel()
	cmd := newFileSignVerifyPGPCmd()
	flag := cmd.Flags().Lookup("allow-legacy-sha1")
	require.NotNil(t, flag, "verify-pgp must expose --allow-legacy-sha1 flag")
	assert.Equal(t, "false", flag.DefValue)
}
