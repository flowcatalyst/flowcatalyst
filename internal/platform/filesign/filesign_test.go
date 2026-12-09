package filesign_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	pfs "github.com/flowcatalyst/flowcatalyst-go/internal/platform/filesign"
	sdkfs "github.com/flowcatalyst/go-sdk/filesign"
)

func TestExportSigner_DisabledByDefault(t *testing.T) {
	t.Parallel()
	signer, err := pfs.NewExportSigner(pfs.ExportSignerConfig{Issuer: "https://platform.example"})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if signer != nil {
		t.Fatalf("expected nil signer when unconfigured")
	}
}

func TestExportSigner_MLDSAWithoutClassicalRejected(t *testing.T) {
	t.Parallel()
	pqKey, err := sdkfs.GenerateMLDSA65Key("pq-only")
	if err != nil {
		t.Fatalf("generate pq: %v", err)
	}
	pqPEM, _ := pqKey.MarshalPrivateKeyPEM()
	_, err = pfs.NewExportSigner(pfs.ExportSignerConfig{
		MLDSAKeyPEM: string(pqPEM),
	})
	if err == nil {
		t.Fatalf("expected error when ML-DSA configured without classical key")
	}
}

func TestExportSigner_ClassicalAndHybridRoundTrip(t *testing.T) {
	t.Parallel()
	edKey, err := sdkfs.GenerateEd25519Key("exp-ed-1")
	if err != nil {
		t.Fatalf("gen ed: %v", err)
	}
	edPEM, _ := edKey.MarshalPrivateKeyPEM()
	pqKey, err := sdkfs.GenerateMLDSA65Key("exp-pq-1")
	if err != nil {
		t.Fatalf("gen pq: %v", err)
	}
	pqPEM, _ := pqKey.MarshalPrivateKeyPEM()

	// Also test retired previous key rotation.
	oldKey, err := sdkfs.GenerateEd25519Key("exp-ed-old")
	if err != nil {
		t.Fatalf("gen old: %v", err)
	}
	oldKS, err := sdkfs.NewKeySet(oldKey.Public())
	if err != nil {
		t.Fatalf("NewKeySet old: %v", err)
	}
	oldJWKS, _ := oldKS.MarshalJWKS()

	signer, err := pfs.NewExportSigner(pfs.ExportSignerConfig{
		Issuer:           "https://platform.example",
		ClassicalKeyPEM:  string(edPEM),
		ClassicalKeyID:   "exp-ed-1",
		MLDSAKeyPEM:      string(pqPEM),
		MLDSAKeyID:       "exp-pq-1",
		PreviousJWKSJSON: string(oldJWKS),
	})
	if err != nil {
		t.Fatalf("NewExportSigner: %v", err)
	}
	if !signer.Hybrid() {
		t.Fatalf("expected hybrid=true")
	}

	// Serve JWKS over HTTP and check 3 keys published (active classical, active PQ, retired old).
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/.well-known/file-signing-keys.json", nil)
	signer.JWKSHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("JWKS status = %d", rec.Code)
	}
	jwksBytes := rec.Body.Bytes()
	var jwksDoc struct {
		Keys []map[string]any `json:"keys"`
	}
	if err := json.Unmarshal(jwksBytes, &jwksDoc); err != nil {
		t.Fatalf("unmarshal JWKS: %v", err)
	}
	if len(jwksDoc.Keys) != 3 {
		t.Fatalf("JWKS key count = %d, want 3", len(jwksDoc.Keys))
	}

	// Sign a multi-file ZIP bundle and verify via unified platform verifier under hybrid policy.
	var zipBuf bytes.Buffer
	_, _, err = signer.WriteSignedZip(&zipBuf, []sdkfs.FileInput{
		{Path: "audit-logs.json", ContentType: "application/json", Reader: bytes.NewReader([]byte(`[{"id":"1"}]`))},
		{Path: "summary.txt", ContentType: "text/plain", Reader: bytes.NewReader([]byte("count=1\n"))},
	}, pfs.ExportOptions{
		ClientID: "clt_acme",
		Purpose:  "audit-export",
		IssuedAt: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("WriteSignedZip: %v", err)
	}

	res, err := pfs.Verify(context.Background(), pfs.VerifyRequest{
		Format:           pfs.FormatFCSigV1,
		Policy:           "hybrid",
		Attached:         true,
		Payload:          zipBuf.Bytes(),
		TrustMaterial:    jwksBytes,
		ExpectedIssuer:   "https://platform.example",
		ExpectedClientID: "clt_acme",
		ExpectedPurpose:  "audit-export",
	})
	if err != nil {
		t.Fatalf("Verify hybrid ZIP: %v", err)
	}
	if !res.Hybrid || res.SignerIdentity != "https://platform.example" {
		t.Fatalf("unexpected result: %+v", res)
	}

	// Also verify HTTP response header signing round-trip.
	payload := []byte(`{"auditLogs":[{"id":"1"}]}`)
	hdr := http.Header{}
	if _, err := signer.SetDownloadHeaders(hdr, "audit-logs.json", "application/json", payload, pfs.ExportOptions{
		Purpose: "audit-export",
	}); err != nil {
		t.Fatalf("SetDownloadHeaders: %v", err)
	}
	if hdr.Get(sdkfs.HeaderContentDigest) == "" {
		t.Fatalf("missing Content-Digest header")
	}
	envBytes, err := sdkfs.ParseManifestHeader(hdr.Get(sdkfs.HeaderSignatureManifest))
	if err != nil {
		t.Fatalf("ParseManifestHeader: %v", err)
	}
	res2, err := pfs.Verify(context.Background(), pfs.VerifyRequest{
		Format:          pfs.FormatFCSigV1,
		Policy:          "hybrid",
		Attached:        false,
		Payload:         payload,
		Signature:       envBytes,
		Filename:        "audit-logs.json",
		TrustMaterial:   jwksBytes,
		ExpectedIssuer:  "https://platform.example",
		ExpectedPurpose: "audit-export",
	})
	if err != nil {
		t.Fatalf("Verify detached HTTP manifest: %v", err)
	}
	if !res2.Hybrid {
		t.Fatalf("expected hybrid=true")
	}
}

func TestUnifiedVerifier_CMSAndPGP(t *testing.T) {
	t.Parallel()
	testdata := filepath.Join("..", "..", "..", "pkg", "fcsdk", "filesign", "testdata")

	// 1. SAP CMS attached vector
	cmsRaw, err := os.ReadFile(filepath.Join(testdata, "cms-sap.json"))
	if err != nil {
		t.Fatalf("read cms-sap.json: %v", err)
	}
	var cmsFile struct {
		Now      string   `json:"now"`
		CertsPem []string `json:"certsPem"`
		Cases    []struct {
			Name            string `json:"name"`
			Attached        bool   `json:"attached"`
			SignatureBase64 string `json:"signatureBase64"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(cmsRaw, &cmsFile); err != nil {
		t.Fatalf("unmarshal cms-sap.json: %v", err)
	}
	now, _ := time.Parse(time.RFC3339, cmsFile.Now)
	var allCerts bytes.Buffer
	for _, c := range cmsFile.CertsPem {
		allCerts.WriteString(c)
		allCerts.WriteByte('\n')
	}
	matchedCMS := false
	for _, c := range cmsFile.Cases {
		if c.Name != "valid_attached_p7m_rsa_sha256" {
			continue
		}
		matchedCMS = true
		sigBytes, _ := base64.StdEncoding.DecodeString(c.SignatureBase64)
		res, err := pfs.Verify(context.Background(), pfs.VerifyRequest{
			Format:        pfs.FormatCMS,
			Attached:      true,
			Payload:       sigBytes,
			TrustMaterial: allCerts.Bytes(),
			Now:           now,
		})
		if err != nil {
			t.Fatalf("Verify CMS attached: %v", err)
		}
		if len(res.Content) == 0 {
			t.Fatalf("expected extracted CMS content")
		}
	}
	if !matchedCMS {
		t.Fatalf("did not find CMS vector")
	}

	// 2. OpenPGP detached vector
	pgpRaw, err := os.ReadFile(filepath.Join(testdata, "pgp.json"))
	if err != nil {
		t.Fatalf("read pgp.json: %v", err)
	}
	var pgpFile struct {
		Now          string `json:"now"`
		PublicKeyAsc string `json:"publicKeyAsc"`
		Cases        []struct {
			Name            string `json:"name"`
			SignatureBase64 string `json:"signatureBase64"`
			PayloadBase64   string `json:"payloadBase64"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(pgpRaw, &pgpFile); err != nil {
		t.Fatalf("unmarshal pgp.json: %v", err)
	}
	pgpNow, _ := time.Parse(time.RFC3339, pgpFile.Now)
	matchedPGP := false
	for _, c := range pgpFile.Cases {
		if c.Name != "valid_detached_armored" {
			continue
		}
		matchedPGP = true
		payload, _ := base64.StdEncoding.DecodeString(c.PayloadBase64)
		sig, _ := base64.StdEncoding.DecodeString(c.SignatureBase64)
		res, err := pfs.Verify(context.Background(), pfs.VerifyRequest{
			Format:        pfs.FormatPGP,
			Attached:      false,
			Payload:       payload,
			Signature:     sig,
			TrustMaterial: []byte(pgpFile.PublicKeyAsc),
			Now:           pgpNow,
		})
		if err != nil {
			t.Fatalf("Verify PGP detached: %v", err)
		}
		if res.PGP == nil || res.PGP.Fingerprint == "" {
			t.Fatalf("expected PGP fingerprint in result")
		}
	}
	if !matchedPGP {
		t.Fatalf("did not find PGP vector")
	}
}
