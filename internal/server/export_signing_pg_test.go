//go:build integration

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatch"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	sdkfs "github.com/flowcatalyst/go-sdk/filesign"
)

func TestExportSigning_DisabledByDefault_NoWellKnownRoute(t *testing.T) {
	pool := testpg.Pool(t)
	r := chi.NewRouter()
	cfg := EnvCfg{
		JWTIssuer:            "https://fc.example.test",
		JWTAccessTokenAlg:    "RS256",
		AuthAllowTestHeaders: true,
	}
	if _, err := WirePlatform(r, pool, cfg, dispatch.Settings{}); err != nil {
		t.Fatalf("WirePlatform: %v", err)
	}

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, sdkfs.WellKnownKeysPath, nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET %s without export signing = %d, want 404", sdkfs.WellKnownKeysPath, rec.Code)
	}
}

func TestExportSigning_HybridWellKnownJWKSAndVerification(t *testing.T) {
	pool := testpg.Pool(t)
	edKey, err := sdkfs.GenerateEd25519Key("plat-ed-1")
	if err != nil {
		t.Fatalf("gen ed: %v", err)
	}
	edPEM, err := edKey.MarshalPrivateKeyPEM()
	if err != nil {
		t.Fatalf("marshal ed: %v", err)
	}
	pqKey, err := sdkfs.GenerateMLDSA65Key("plat-pq-1")
	if err != nil {
		t.Fatalf("gen pq: %v", err)
	}
	pqPEM, err := pqKey.MarshalPrivateKeyPEM()
	if err != nil {
		t.Fatalf("marshal pq: %v", err)
	}

	r := chi.NewRouter()
	cfg := EnvCfg{
		JWTIssuer:                "https://fc.example.test",
		JWTAccessTokenAlg:        "RS256",
		AuthAllowTestHeaders:     true,
		ExportSigningKeyPEM:      string(edPEM),
		ExportSigningKeyID:       "plat-ed-1",
		ExportSigningMLDSAKeyPEM: string(pqPEM),
		ExportSigningMLDSAKeyID:  "plat-pq-1",
	}
	if _, err := WirePlatform(r, pool, cfg, dispatch.Settings{}); err != nil {
		t.Fatalf("WirePlatform: %v", err)
	}

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, sdkfs.WellKnownKeysPath, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200 (body=%s)", sdkfs.WellKnownKeysPath, rec.Code, rec.Body.String())
	}

	var doc struct {
		Keys []map[string]any `json:"keys"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("unmarshal JWKS: %v", err)
	}
	if len(doc.Keys) != 2 {
		t.Fatalf("JWKS keys = %d, want 2", len(doc.Keys))
	}

	ks, err := sdkfs.ParseJWKS(rec.Body.Bytes())
	if err != nil {
		t.Fatalf("ParseJWKS: %v", err)
	}
	var zipBuf bytes.Buffer
	if _, _, err := sdkfs.WriteSignedZip(&zipBuf, []*sdkfs.SigningKey{edKey, pqKey}, []sdkfs.FileInput{
		{Path: "export.json", ContentType: "application/json", Reader: bytes.NewReader([]byte(`{"ok":true}`))},
	}, sdkfs.SignOptions{Issuer: cfg.JWTIssuer, Purpose: "audit-export"}); err != nil {
		t.Fatalf("WriteSignedZip: %v", err)
	}
	vm, err := sdkfs.VerifySignedZip(context.Background(), bytes.NewReader(zipBuf.Bytes()), int64(zipBuf.Len()), ks, sdkfs.VerifyOptions{
		Policy:          sdkfs.PolicyHybrid,
		ExpectedIssuer:  cfg.JWTIssuer,
		ExpectedPurpose: "audit-export",
	})
	if err != nil {
		t.Fatalf("VerifySignedZip: %v", err)
	}
	if !vm.Hybrid {
		t.Fatalf("expected hybrid=true")
	}
}
