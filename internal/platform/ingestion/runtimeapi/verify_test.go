package runtimeapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	pfs "github.com/flowcatalyst/flowcatalyst-go/internal/platform/filesign"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/ingestion"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httpcompat"
	sdkfs "github.com/flowcatalyst/go-sdk/filesign"
)

func testIngestion(clientID string) *ingestion.Ingestion {
	return &ingestion.Ingestion{
		ID:       "ing_000000000001",
		ClientID: ids.ClientID(clientID),
	}
}

func statusAndCode(t *testing.T, err error) (int, string) {
	t.Helper()
	require.Error(t, err)
	if em, ok := errors.AsType[*httpcompat.ErrorModel](err); ok {
		return em.GetStatus(), em.Code
	}
	if se, ok := errors.AsType[huma.StatusError](err); ok {
		return se.GetStatus(), err.Error()
	}
	return 0, err.Error()
}

func TestVerifyAgainstConfig_FCSigV1_DetachedAndAttached(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	edKey, err := sdkfs.GenerateEd25519Key("partner-ed-1")
	require.NoError(t, err)
	edPEM, err := edKey.MarshalPrivateKeyPEM()
	require.NoError(t, err)
	pqKey, err := sdkfs.GenerateMLDSA65Key("partner-pq-1")
	require.NoError(t, err)
	pqPEM, err := pqKey.MarshalPrivateKeyPEM()
	require.NoError(t, err)

	signer, err := pfs.NewExportSigner(pfs.ExportSignerConfig{
		Issuer:          "https://partner.example",
		ClassicalKeyPEM: string(edPEM),
		ClassicalKeyID:  "partner-ed-1",
		MLDSAKeyPEM:     string(pqPEM),
		MLDSAKeyID:      "partner-pq-1",
	})
	require.NoError(t, err)
	jwksBytes, err := signer.PublicKeySet().MarshalJWKS()
	require.NoError(t, err)

	state := &State{}
	ing := testIngestion("clt_tenant_a")
	payload := []byte(`{"invoice":"INV-1001","amount":42}`)

	// 1. Detached hybrid fcsig-v1 (matching clientId).
	_, envBytes, err := signer.SignBytes("invoice.json", "application/json", payload, pfs.ExportOptions{
		ClientID: "clt_tenant_a",
		Purpose:  "invoice-feed",
	})
	require.NoError(t, err)

	svDetached := &ingestion.SignatureVerification{
		Format:          ingestion.SigFormatFCSigV1,
		Policy:          ingestion.SigPolicyHybrid,
		Attached:        false,
		ExpectedIssuer:  "https://partner.example",
		ExpectedPurpose: "invoice-feed",
	}
	resp, err := state.verifyAgainstConfig(ctx, ing, svDetached, jwksBytes, VerifySignatureRequest{
		PayloadBase64:   base64.StdEncoding.EncodeToString(payload),
		SignatureBase64: base64.StdEncoding.EncodeToString(envBytes),
		Filename:        "invoice.json",
	})
	require.NoError(t, err)
	assert.True(t, resp.Valid)
	assert.Equal(t, pfs.FormatFCSigV1, resp.Format)
	assert.True(t, resp.Hybrid)
	assert.Equal(t, "https://partner.example", resp.SignerIdentity)
	assert.ElementsMatch(t, []string{sdkfs.AlgEdDSA, sdkfs.AlgMLDSA65}, resp.Algorithms)
	assert.Empty(t, resp.ContentBase64)

	// 2. Partner manifest omitting clientId is allowed.
	_, noClientEnv, err := signer.SignBytes("invoice.json", "application/json", payload, pfs.ExportOptions{
		Purpose: "invoice-feed",
	})
	require.NoError(t, err)
	respNoClient, err := state.verifyAgainstConfig(ctx, ing, svDetached, jwksBytes, VerifySignatureRequest{
		PayloadBase64:   base64.StdEncoding.EncodeToString(payload),
		SignatureBase64: base64.StdEncoding.EncodeToString(noClientEnv),
		Filename:        "invoice.json",
	})
	require.NoError(t, err)
	assert.True(t, respNoClient.Valid)

	// 3. Cross-tenant clientId replay (signed for clt_tenant_b, verified on clt_tenant_a) is rejected with 422.
	_, crossTenantEnv, err := signer.SignBytes("invoice.json", "application/json", payload, pfs.ExportOptions{
		ClientID: "clt_tenant_b",
		Purpose:  "invoice-feed",
	})
	require.NoError(t, err)
	_, err = state.verifyAgainstConfig(ctx, ing, svDetached, jwksBytes, VerifySignatureRequest{
		PayloadBase64:   base64.StdEncoding.EncodeToString(payload),
		SignatureBase64: base64.StdEncoding.EncodeToString(crossTenantEnv),
		Filename:        "invoice.json",
	})
	status, code := statusAndCode(t, err)
	assert.Equal(t, http.StatusUnprocessableEntity, status)
	assert.Equal(t, "SIGNATURE_INVALID", code)
	assert.Contains(t, err.Error(), "client_mismatch")

	// 4. Missing detached signature -> 422 SIGNATURE_INVALID.
	_, err = state.verifyAgainstConfig(ctx, ing, svDetached, jwksBytes, VerifySignatureRequest{
		PayloadBase64: base64.StdEncoding.EncodeToString(payload),
	})
	status, code = statusAndCode(t, err)
	assert.Equal(t, http.StatusUnprocessableEntity, status)
	assert.Equal(t, "SIGNATURE_INVALID", code)

	// 5. Tampered payload -> 422 SIGNATURE_INVALID.
	_, err = state.verifyAgainstConfig(ctx, ing, svDetached, jwksBytes, VerifySignatureRequest{
		PayloadBase64:   base64.StdEncoding.EncodeToString([]byte(`{"invoice":"INV-1001","amount":999999}`)),
		SignatureBase64: base64.StdEncoding.EncodeToString(envBytes),
		Filename:        "invoice.json",
	})
	status, code = statusAndCode(t, err)
	assert.Equal(t, http.StatusUnprocessableEntity, status)
	assert.Equal(t, "SIGNATURE_INVALID", code)

	// 6. Attached single-file signed ZIP extracts verified inner payload into ContentBase64.
	var singleZip bytes.Buffer
	_, _, err = signer.WriteSignedZip(&singleZip, []sdkfs.FileInput{
		{Path: "invoice.json", ContentType: "application/json", Reader: bytes.NewReader(payload)},
	}, pfs.ExportOptions{ClientID: "clt_tenant_a", Purpose: "invoice-feed"})
	require.NoError(t, err)

	svAttached := &ingestion.SignatureVerification{
		Format:          ingestion.SigFormatFCSigV1,
		Policy:          ingestion.SigPolicyHybrid,
		Attached:        true,
		ExpectedIssuer:  "https://partner.example",
		ExpectedPurpose: "invoice-feed",
	}
	zipResp, err := state.verifyAgainstConfig(ctx, ing, svAttached, jwksBytes, VerifySignatureRequest{
		PayloadBase64: base64.StdEncoding.EncodeToString(singleZip.Bytes()),
	})
	require.NoError(t, err)
	assert.True(t, zipResp.Valid)
	assert.True(t, zipResp.Hybrid)
	extracted, err := base64.StdEncoding.DecodeString(zipResp.ContentBase64)
	require.NoError(t, err)
	assert.Equal(t, payload, extracted)

	// 7. Attached multi-file signed ZIP: refused without filename, extracts requested file when filename given.
	var multiZip bytes.Buffer
	secondPayload := []byte("summary=ok\n")
	_, _, err = signer.WriteSignedZip(&multiZip, []sdkfs.FileInput{
		{Path: "invoice.json", ContentType: "application/json", Reader: bytes.NewReader(payload)},
		{Path: "summary.txt", ContentType: "text/plain", Reader: bytes.NewReader(secondPayload)},
	}, pfs.ExportOptions{ClientID: "clt_tenant_a", Purpose: "invoice-feed"})
	require.NoError(t, err)

	_, err = state.verifyAgainstConfig(ctx, ing, svAttached, jwksBytes, VerifySignatureRequest{
		PayloadBase64: base64.StdEncoding.EncodeToString(multiZip.Bytes()),
	})
	status, code = statusAndCode(t, err)
	assert.Equal(t, http.StatusUnprocessableEntity, status)
	assert.Equal(t, "SIGNATURE_INVALID", code)

	multiResp, err := state.verifyAgainstConfig(ctx, ing, svAttached, jwksBytes, VerifySignatureRequest{
		PayloadBase64: base64.StdEncoding.EncodeToString(multiZip.Bytes()),
		Filename:      "summary.txt",
	})
	require.NoError(t, err)
	extracted2, err := base64.StdEncoding.DecodeString(multiResp.ContentBase64)
	require.NoError(t, err)
	assert.Equal(t, secondPayload, extracted2)
}

func TestVerifyAgainstConfig_FCSigV1_JWKSURL_And_Transient503(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	edKey, err := sdkfs.GenerateEd25519Key("jwks-ed-1")
	require.NoError(t, err)
	edPEM, err := edKey.MarshalPrivateKeyPEM()
	require.NoError(t, err)
	signer, err := pfs.NewExportSigner(pfs.ExportSignerConfig{
		Issuer:          "https://jwks.example",
		ClassicalKeyPEM: string(edPEM),
		ClassicalKeyID:  "jwks-ed-1",
	})
	require.NoError(t, err)
	jwksBytes, err := signer.PublicKeySet().MarshalJWKS()
	require.NoError(t, err)

	payload := []byte("hello jwks")
	_, envBytes, err := signer.SignBytes("a.txt", "text/plain", payload, pfs.ExportOptions{})
	require.NoError(t, err)

	// Working HTTPS JWKS endpoint (using test TLS client).
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jwksBytes)
	}))
	defer srv.Close()

	state := &State{JWKSHTTPClient: srv.Client()}
	sv := &ingestion.SignatureVerification{
		Format:  ingestion.SigFormatFCSigV1,
		JWKSURL: srv.URL + "/.well-known/file-signing-keys.json",
	}
	resp, err := state.verifyAgainstConfig(ctx, testIngestion("clt_1"), sv, nil, VerifySignatureRequest{
		PayloadBase64:   base64.StdEncoding.EncodeToString(payload),
		SignatureBase64: base64.StdEncoding.EncodeToString(envBytes),
	})
	require.NoError(t, err)
	assert.True(t, resp.Valid)

	// Plaintext http:// JWKSURL is refused (422).
	_, err = state.verifyAgainstConfig(ctx, testIngestion("clt_1"), &ingestion.SignatureVerification{
		Format:  ingestion.SigFormatFCSigV1,
		JWKSURL: "http://partner.example/.well-known/jwks.json",
	}, nil, VerifySignatureRequest{
		PayloadBase64:   base64.StdEncoding.EncodeToString(payload),
		SignatureBase64: base64.StdEncoding.EncodeToString(envBytes),
	})
	status, code := statusAndCode(t, err)
	assert.Equal(t, http.StatusUnprocessableEntity, status)
	assert.Equal(t, "SIGNATURE_INVALID", code)

	// Failing JWKS endpoint (500) returns 503 JWKS_UNAVAILABLE (retryable).
	downSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer downSrv.Close()
	downState := &State{JWKSHTTPClient: downSrv.Client()}
	_, err = downState.verifyAgainstConfig(ctx, testIngestion("clt_1"), &ingestion.SignatureVerification{
		Format:  ingestion.SigFormatFCSigV1,
		JWKSURL: downSrv.URL + "/.well-known/file-signing-keys.json",
	}, nil, VerifySignatureRequest{
		PayloadBase64:   base64.StdEncoding.EncodeToString(payload),
		SignatureBase64: base64.StdEncoding.EncodeToString(envBytes),
	})
	status, code = statusAndCode(t, err)
	assert.Equal(t, http.StatusServiceUnavailable, status)
	assert.Equal(t, "JWKS_UNAVAILABLE", code)

	// Default production client blocks loopback SSRF even over HTTPS -> 422 SIGNATURE_INVALID (not 503).
	prodState := &State{}
	_, err = prodState.verifyAgainstConfig(ctx, testIngestion("clt_1"), &ingestion.SignatureVerification{
		Format:  ingestion.SigFormatFCSigV1,
		JWKSURL: srv.URL + "/.well-known/file-signing-keys.json",
	}, nil, VerifySignatureRequest{
		PayloadBase64:   base64.StdEncoding.EncodeToString(payload),
		SignatureBase64: base64.StdEncoding.EncodeToString(envBytes),
	})
	status, code = statusAndCode(t, err)
	assert.Equal(t, http.StatusUnprocessableEntity, status)
	assert.Equal(t, "SIGNATURE_INVALID", code)
}

func TestVerifyAgainstConfig_CMS_DetachedAndAttached(t *testing.T) {
	t.Parallel()
	testdata := filepath.Join("..", "..", "..", "..", "pkg", "fcsdk", "filesign", "testdata")
	raw, err := os.ReadFile(filepath.Join(testdata, "cms-sap.json"))
	require.NoError(t, err)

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
	require.NoError(t, json.Unmarshal(raw, &cmsFile))
	now, err := time.Parse(time.RFC3339, cmsFile.Now)
	require.NoError(t, err)
	var certs bytes.Buffer
	for _, c := range cmsFile.CertsPem {
		certs.WriteString(c)
		certs.WriteByte('\n')
	}

	state := &State{Now: func() time.Time { return now }}
	ing := testIngestion("clt_sap")

	checkedDetached, checkedAttached := false, false
	for _, c := range cmsFile.Cases {
		switch c.Name {
		case "valid_detached_der_pinned_sap_pse":
			checkedDetached = true
			resp, err := state.verifyAgainstConfig(context.Background(), ing, &ingestion.SignatureVerification{
				Format:   ingestion.SigFormatCMS,
				Attached: false,
			}, certs.Bytes(), VerifySignatureRequest{
				PayloadBase64:   c.PayloadBase64,
				SignatureBase64: c.SignatureBase64,
			})
			require.NoError(t, err)
			assert.True(t, resp.Valid)
			assert.Equal(t, pfs.FormatCMS, resp.Format)
			assert.NotEmpty(t, resp.SignerIdentity)
			assert.Empty(t, resp.ContentBase64)

			// Tampered payload rejected with 422.
			_, err = state.verifyAgainstConfig(context.Background(), ing, &ingestion.SignatureVerification{
				Format:   ingestion.SigFormatCMS,
				Attached: false,
			}, certs.Bytes(), VerifySignatureRequest{
				PayloadBase64:   base64.StdEncoding.EncodeToString([]byte("tampered")),
				SignatureBase64: c.SignatureBase64,
			})
			status, code := statusAndCode(t, err)
			assert.Equal(t, http.StatusUnprocessableEntity, status)
			assert.Equal(t, "SIGNATURE_INVALID", code)

		case "valid_attached_p7m_rsa_sha256":
			checkedAttached = true
			resp, err := state.verifyAgainstConfig(context.Background(), ing, &ingestion.SignatureVerification{
				Format:   ingestion.SigFormatCMS,
				Attached: true,
			}, certs.Bytes(), VerifySignatureRequest{
				PayloadBase64: c.SignatureBase64,
			})
			require.NoError(t, err)
			assert.True(t, resp.Valid)
			assert.Equal(t, pfs.FormatCMS, resp.Format)
			assert.NotEmpty(t, resp.ContentBase64)
			content, err := base64.StdEncoding.DecodeString(resp.ContentBase64)
			require.NoError(t, err)
			assert.NotEmpty(t, content)
		}
	}
	require.True(t, checkedDetached, "missing CMS detached test vector")
	require.True(t, checkedAttached, "missing CMS attached test vector")
}

func TestVerifyAgainstConfig_PGP_DetachedAndInline(t *testing.T) {
	t.Parallel()
	testdata := filepath.Join("..", "..", "..", "..", "pkg", "fcsdk", "filesign", "testdata")
	raw, err := os.ReadFile(filepath.Join(testdata, "pgp.json"))
	require.NoError(t, err)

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
	require.NoError(t, json.Unmarshal(raw, &pgpFile))
	now, err := time.Parse(time.RFC3339, pgpFile.Now)
	require.NoError(t, err)

	state := &State{Now: func() time.Time { return now }}
	ing := testIngestion("clt_pgp")

	checkedDetached, checkedInline := false, false
	for _, c := range pgpFile.Cases {
		switch c.Name {
		case "valid_detached_armored":
			checkedDetached = true
			resp, err := state.verifyAgainstConfig(context.Background(), ing, &ingestion.SignatureVerification{
				Format:   ingestion.SigFormatPGP,
				Attached: false,
			}, []byte(pgpFile.PublicKeyAsc), VerifySignatureRequest{
				PayloadBase64:   c.PayloadBase64,
				SignatureBase64: c.SignatureBase64,
			})
			require.NoError(t, err)
			assert.True(t, resp.Valid)
			assert.Equal(t, pfs.FormatPGP, resp.Format)
			assert.NotEmpty(t, resp.SignerIdentity)

			// Tampered payload refused with 422.
			_, err = state.verifyAgainstConfig(context.Background(), ing, &ingestion.SignatureVerification{
				Format:   ingestion.SigFormatPGP,
				Attached: false,
			}, []byte(pgpFile.PublicKeyAsc), VerifySignatureRequest{
				PayloadBase64:   base64.StdEncoding.EncodeToString([]byte("tampered pgp payload")),
				SignatureBase64: c.SignatureBase64,
			})
			status, code := statusAndCode(t, err)
			assert.Equal(t, http.StatusUnprocessableEntity, status)
			assert.Equal(t, "SIGNATURE_INVALID", code)

		case "valid_inline_clearsigned":
			checkedInline = true
			resp, err := state.verifyAgainstConfig(context.Background(), ing, &ingestion.SignatureVerification{
				Format:   ingestion.SigFormatPGP,
				Attached: true,
			}, []byte(pgpFile.PublicKeyAsc), VerifySignatureRequest{
				PayloadBase64: c.SignatureBase64,
			})
			require.NoError(t, err)
			assert.True(t, resp.Valid)
			assert.Equal(t, pfs.FormatPGP, resp.Format)
			assert.NotEmpty(t, resp.ContentBase64)
			content, err := base64.StdEncoding.DecodeString(resp.ContentBase64)
			require.NoError(t, err)
			wantPayload, err := base64.StdEncoding.DecodeString(c.PayloadBase64)
			require.NoError(t, err)
			assert.Equal(t, string(bytes.TrimSpace(wantPayload)), string(bytes.TrimSpace(content)))
		}
	}
	require.True(t, checkedDetached, "missing PGP detached test vector")
	require.True(t, checkedInline, "missing PGP inline test vector")
}
