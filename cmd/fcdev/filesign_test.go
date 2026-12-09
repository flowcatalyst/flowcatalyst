package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
