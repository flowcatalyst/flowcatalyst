package filesign_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pfs "github.com/flowcatalyst/flowcatalyst-go/internal/platform/filesign"
	sdkfs "github.com/flowcatalyst/go-sdk/filesign"
	"github.com/flowcatalyst/go-sdk/filesign/cms"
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

func TestExportSigner_DerivedKIDCanonicalPublicKey(t *testing.T) {
	t.Parallel()
	edKey, err := sdkfs.GenerateEd25519Key("tmp-ed")
	if err != nil {
		t.Fatalf("gen ed: %v", err)
	}
	edPEM, err := edKey.MarshalPrivateKeyPEM()
	if err != nil {
		t.Fatalf("marshal ed: %v", err)
	}
	pqKey, err := sdkfs.GenerateMLDSA65Key("tmp-pq")
	if err != nil {
		t.Fatalf("gen pq: %v", err)
	}
	pqPEM, err := pqKey.MarshalPrivateKeyPEM()
	if err != nil {
		t.Fatalf("marshal pq: %v", err)
	}

	// Reformat PEMs with CRLF line endings and leading/trailing whitespace.
	edCRLF := "\r\n  " + strings.ReplaceAll(string(edPEM), "\n", "\r\n") + "\r\n"
	pqCRLF := "\n\n" + strings.ReplaceAll(string(pqPEM), "\n", "\r\n") + "  \n"

	s1, err := pfs.NewExportSigner(pfs.ExportSignerConfig{
		ClassicalKeyPEM: string(edPEM),
		MLDSAKeyPEM:     string(pqPEM),
	})
	if err != nil {
		t.Fatalf("NewExportSigner s1: %v", err)
	}
	s2, err := pfs.NewExportSigner(pfs.ExportSignerConfig{
		ClassicalKeyPEM: edCRLF,
		MLDSAKeyPEM:     pqCRLF,
	})
	if err != nil {
		t.Fatalf("NewExportSigner s2: %v", err)
	}

	jwks1, err := s1.PublicKeySet().MarshalJWKS()
	if err != nil {
		t.Fatalf("MarshalJWKS s1: %v", err)
	}
	jwks2, err := s2.PublicKeySet().MarshalJWKS()
	if err != nil {
		t.Fatalf("MarshalJWKS s2: %v", err)
	}
	if !bytes.Equal(jwks1, jwks2) {
		t.Fatalf("derived kids changed across PEM formatting:\n%s\nvs\n%s", jwks1, jwks2)
	}

	// RSA PKCS#1 vs PKCS#8 private key encoding for the exact same key pair must yield the same kid.
	rsaPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("gen rsa: %v", err)
	}
	pkcs1PEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(rsaPriv)})
	pkcs8DER, err := x509.MarshalPKCS8PrivateKey(rsaPriv)
	if err != nil {
		t.Fatalf("marshal pkcs8: %v", err)
	}
	pkcs8PEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8DER})

	r1, err := pfs.NewExportSigner(pfs.ExportSignerConfig{ClassicalKeyPEM: string(pkcs1PEM)})
	if err != nil {
		t.Fatalf("NewExportSigner pkcs1: %v", err)
	}
	r2, err := pfs.NewExportSigner(pfs.ExportSignerConfig{ClassicalKeyPEM: string(pkcs8PEM)})
	if err != nil {
		t.Fatalf("NewExportSigner pkcs8: %v", err)
	}
	rj1, _ := r1.PublicKeySet().MarshalJWKS()
	rj2, _ := r2.PublicKeySet().MarshalJWKS()
	if !bytes.Equal(rj1, rj2) {
		t.Fatalf("derived RSA kid changed between PKCS#1 and PKCS#8:\n%s\nvs\n%s", rj1, rj2)
	}
}

func TestUnifiedVerifier_StreamingAndBounds(t *testing.T) {
	t.Parallel()
	// 1. Streaming fcsig-v1 detached via PayloadReader and attached ZIP via PayloadReaderAt.
	edKey, err := sdkfs.GenerateEd25519Key("stream-ed-1")
	if err != nil {
		t.Fatalf("gen ed: %v", err)
	}
	edPEM, _ := edKey.MarshalPrivateKeyPEM()
	signer, err := pfs.NewExportSigner(pfs.ExportSignerConfig{
		Issuer:          "https://stream.example",
		ClassicalKeyPEM: string(edPEM),
		ClassicalKeyID:  "stream-ed-1",
	})
	if err != nil {
		t.Fatalf("NewExportSigner: %v", err)
	}
	jwksBytes, _ := signer.PublicKeySet().MarshalJWKS()

	payload := []byte("streaming payload bytes 0123456789")
	_, envBytes, err := signer.SignBytes("data.csv", "text/csv", payload, pfs.ExportOptions{Purpose: "ingest"})
	if err != nil {
		t.Fatalf("SignBytes: %v", err)
	}
	if _, err := pfs.Verify(context.Background(), pfs.VerifyRequest{
		Format:        pfs.FormatFCSigV1,
		Attached:      false,
		PayloadReader: bytes.NewReader(payload),
		Signature:     envBytes,
		Filename:      "data.csv",
		TrustMaterial: jwksBytes,
	}); err != nil {
		t.Fatalf("Verify streaming detached fcsig-v1: %v", err)
	}

	var zipBuf bytes.Buffer
	if _, _, err := signer.WriteSignedZip(&zipBuf, []sdkfs.FileInput{
		{Path: "data.csv", ContentType: "text/csv", Reader: bytes.NewReader(payload)},
	}, pfs.ExportOptions{Purpose: "ingest"}); err != nil {
		t.Fatalf("WriteSignedZip: %v", err)
	}
	zipData := zipBuf.Bytes()
	if _, err := pfs.Verify(context.Background(), pfs.VerifyRequest{
		Format:          pfs.FormatFCSigV1,
		Attached:        true,
		PayloadReaderAt: bytes.NewReader(zipData),
		PayloadSize:     int64(len(zipData)),
		TrustMaterial:   jwksBytes,
	}); err != nil {
		t.Fatalf("Verify PayloadReaderAt signed ZIP: %v", err)
	}

	// 2. Streaming detached CMS and bounded attached CMS cap via PayloadReader + MaxAttachedBytes.
	testdata := filepath.Join("..", "..", "..", "pkg", "fcsdk", "filesign", "testdata")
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
			PayloadBase64   string `json:"payloadBase64"`
			SignatureBase64 string `json:"signatureBase64"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(cmsRaw, &cmsFile); err != nil {
		t.Fatalf("unmarshal cms-sap.json: %v", err)
	}
	cmsNow, _ := time.Parse(time.RFC3339, cmsFile.Now)
	var allCerts bytes.Buffer
	for _, c := range cmsFile.CertsPem {
		allCerts.WriteString(c)
		allCerts.WriteByte('\n')
	}
	matchedDetachedCMS, matchedAttachedCMS := false, false
	for _, c := range cmsFile.Cases {
		switch c.Name {
		case "valid_detached_der_pinned_sap_pse":
			matchedDetachedCMS = true
			pBytes, _ := base64.StdEncoding.DecodeString(c.PayloadBase64)
			sBytes, _ := base64.StdEncoding.DecodeString(c.SignatureBase64)
			if _, err := pfs.Verify(context.Background(), pfs.VerifyRequest{
				Format:        pfs.FormatCMS,
				Attached:      false,
				PayloadReader: bytes.NewReader(pBytes),
				Signature:     sBytes,
				TrustMaterial: allCerts.Bytes(),
				Now:           cmsNow,
			}); err != nil {
				t.Fatalf("Verify streaming detached CMS: %v", err)
			}
		case "valid_attached_p7m_rsa_sha256":
			matchedAttachedCMS = true
			sBytes, _ := base64.StdEncoding.DecodeString(c.SignatureBase64)
			// Succeeds via PayloadReader when within MaxAttachedBytes.
			res, err := pfs.Verify(context.Background(), pfs.VerifyRequest{
				Format:           pfs.FormatCMS,
				Attached:         true,
				PayloadReader:    bytes.NewReader(sBytes),
				MaxAttachedBytes: int64(len(sBytes)),
				TrustMaterial:    allCerts.Bytes(),
				Now:              cmsNow,
			})
			if err != nil || len(res.Content) == 0 {
				t.Fatalf("Verify bounded attached CMS: res=%+v err=%v", res, err)
			}
			// Refused when exceeding MaxAttachedBytes.
			_, err = pfs.Verify(context.Background(), pfs.VerifyRequest{
				Format:           pfs.FormatCMS,
				Attached:         true,
				PayloadReader:    bytes.NewReader(sBytes),
				MaxAttachedBytes: 16,
				TrustMaterial:    allCerts.Bytes(),
				Now:              cmsNow,
			})
			if err == nil || !pfs.IsSignatureError(err) || cms.ReasonOf(err) != cms.ReasonEnvelopeTooLarge {
				t.Fatalf("expected CMS envelope_too_large, got %v", err)
			}
		}
	}
	if !matchedDetachedCMS || !matchedAttachedCMS {
		t.Fatalf("expected both CMS vectors to match (detached=%v attached=%v)", matchedDetachedCMS, matchedAttachedCMS)
	}

	// 3. Streaming detached PGP and bounded inline PGP cap.
	pgpRaw, err := os.ReadFile(filepath.Join(testdata, "pgp.json"))
	if err != nil {
		t.Fatalf("read pgp.json: %v", err)
	}
	var pgpFile struct {
		Now          string `json:"now"`
		PublicKeyAsc string `json:"publicKeyAsc"`
		Cases        []struct {
			Name            string `json:"name"`
			Inline          bool   `json:"inline"`
			SignatureBase64 string `json:"signatureBase64"`
			PayloadBase64   string `json:"payloadBase64"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(pgpRaw, &pgpFile); err != nil {
		t.Fatalf("unmarshal pgp.json: %v", err)
	}
	pgpNow, _ := time.Parse(time.RFC3339, pgpFile.Now)
	for _, c := range pgpFile.Cases {
		if c.Name == "valid_detached_armored" {
			pBytes, _ := base64.StdEncoding.DecodeString(c.PayloadBase64)
			sBytes, _ := base64.StdEncoding.DecodeString(c.SignatureBase64)
			if _, err := pfs.Verify(context.Background(), pfs.VerifyRequest{
				Format:        pfs.FormatPGP,
				Attached:      false,
				PayloadReader: bytes.NewReader(pBytes),
				Signature:     sBytes,
				TrustMaterial: []byte(pgpFile.PublicKeyAsc),
				Now:           pgpNow,
			}); err != nil {
				t.Fatalf("Verify streaming detached PGP: %v", err)
			}
		}
		if c.Inline && strings.HasPrefix(c.Name, "valid_") {
			sBytes, _ := base64.StdEncoding.DecodeString(c.SignatureBase64)
			_, err := pfs.Verify(context.Background(), pfs.VerifyRequest{
				Format:           pfs.FormatPGP,
				Attached:         true,
				PayloadReader:    bytes.NewReader(sBytes),
				MaxAttachedBytes: 16,
				TrustMaterial:    []byte(pgpFile.PublicKeyAsc),
				Now:              pgpNow,
			})
			if err == nil || !pfs.IsSignatureError(err) {
				t.Fatalf("expected PGP envelope_too_large for %s, got %v", c.Name, err)
			}
		}
	}
}
