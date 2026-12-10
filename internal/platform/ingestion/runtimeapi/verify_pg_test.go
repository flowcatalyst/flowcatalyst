//go:build integration

package runtimeapi_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pfs "github.com/flowcatalyst/flowcatalyst-go/internal/platform/filesign"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/ingestion"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/ingestion/runtimeapi"
	sdkfs "github.com/flowcatalyst/go-sdk/filesign"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

func verifyPath(id, runtimeID string) string {
	return base + "/ingestions/" + id + "/verify-signature?runtimeId=" + runtimeID
}

func (e *env) saveWithSignature(code, source string, sv *ingestion.SignatureVerification) *ingestion.Ingestion {
	e.t.Helper()
	def, err := ingestion.ParseDefinition([]byte(e.definitionJSON(source)))
	require.NoError(e.t, err)
	def.SignatureVerification = sv
	i := ingestion.New(e.app.ID, e.client.ID, code, def, true, nil, nil)
	e.persist(e.uow(), func(ctx context.Context, tx *usecasepgx.DbTx) error { return e.repo.Persist(ctx, i, tx) })
	return i
}

func TestVerifySignature_HTTPAndPostgresRoundTrip(t *testing.T) {
	e := newEnv(t)
	cid := string(e.client.ID)
	rt := "rt-" + unique()

	// 1. Ingestion without signatureVerification returns 400 SIGNATURE_NOT_CONFIGURED.
	plainIng := e.save("no-sig", sqsSource, true)
	require.Len(t, e.poll(rt, ingestion.ContractVersion).list("ingestions"), 1)

	r := e.do(http.MethodPost, verifyPath(plainIng.ID, rt), runtimeapi.VerifySignatureRequest{
		PayloadBase64: base64.StdEncoding.EncodeToString([]byte("hello")),
	})
	assert.Equal(t, http.StatusBadRequest, r.code, r.raw)
	assert.Contains(t, r.raw, "SIGNATURE_NOT_CONFIGURED")

	// 2. Ingestion with fcsig-v1 hybrid signatureVerification backed by a bound client trustSecret.
	edKey, err := sdkfs.GenerateEd25519Key("pg-ed-1")
	require.NoError(t, err)
	edPEM, err := edKey.MarshalPrivateKeyPEM()
	require.NoError(t, err)
	pqKey, err := sdkfs.GenerateMLDSA65Key("pg-pq-1")
	require.NoError(t, err)
	pqPEM, err := pqKey.MarshalPrivateKeyPEM()
	require.NoError(t, err)
	signer, err := pfs.NewExportSigner(pfs.ExportSignerConfig{
		Issuer:          "https://partner.pg.test",
		ClassicalKeyPEM: string(edPEM),
		ClassicalKeyID:  "pg-ed-1",
		MLDSAKeyPEM:     string(pqPEM),
		MLDSAKeyID:      "pg-pq-1",
	})
	require.NoError(t, err)
	jwksBytes, err := signer.PublicKeySet().MarshalJWKS()
	require.NoError(t, err)

	e.setSecret("partner-jwks", string(jwksBytes), &cid)
	signedIng := e.saveWithSignature("signed-zip", sqsSource, &ingestion.SignatureVerification{
		Format:          ingestion.SigFormatFCSigV1,
		Policy:          ingestion.SigPolicyHybrid,
		Attached:        true,
		TrustSecret:     &ingestion.SecretRef{Name: "partner-jwks"},
		ExpectedIssuer:  "https://partner.pg.test",
		ExpectedPurpose: "orders-feed",
	})

	// Poll returns signatureVerification hydrated from ing_versions.
	pollResp := e.poll(rt, ingestion.ContractVersion)
	foundSignedInPoll := false
	for _, item := range pollResp.list("ingestions") {
		if item["id"] == signedIng.ID {
			sv, ok := item["signatureVerification"].(map[string]any)
			require.True(t, ok, "poll must include signatureVerification")
			assert.Equal(t, ingestion.SigFormatFCSigV1, sv["format"])
			assert.Equal(t, ingestion.SigPolicyHybrid, sv["policy"])
			foundSignedInPoll = true
		}
	}
	require.True(t, foundSignedInPoll, "signed ingestion must appear in poll")

	payload := []byte(`{"orderId":"ord-99"}`)
	var zipBuf bytes.Buffer
	_, _, err = signer.WriteSignedZip(&zipBuf, []sdkfs.FileInput{
		{Path: "order.json", ContentType: "application/json", Reader: bytes.NewReader(payload)},
	}, pfs.ExportOptions{ClientID: cid, Purpose: "orders-feed"})
	require.NoError(t, err)

	r = e.do(http.MethodPost, verifyPath(signedIng.ID, rt), runtimeapi.VerifySignatureRequest{
		PayloadBase64: base64.StdEncoding.EncodeToString(zipBuf.Bytes()),
	})
	require.Equal(t, http.StatusOK, r.code, r.raw)
	var out runtimeapi.VerifySignatureResponse
	require.NoError(t, json.Unmarshal([]byte(r.raw), &out))
	assert.True(t, out.Valid)
	assert.Equal(t, pfs.FormatFCSigV1, out.Format)
	assert.True(t, out.Hybrid)
	assert.Equal(t, "https://partner.pg.test", out.SignerIdentity)
	extracted, err := base64.StdEncoding.DecodeString(out.ContentBase64)
	require.NoError(t, err)
	assert.Equal(t, payload, extracted)

	// 3. Cross-tenant clientId replay is refused with 422 SIGNATURE_INVALID.
	var wrongClientZip bytes.Buffer
	_, _, err = signer.WriteSignedZip(&wrongClientZip, []sdkfs.FileInput{
		{Path: "order.json", ContentType: "application/json", Reader: bytes.NewReader(payload)},
	}, pfs.ExportOptions{ClientID: "clt_other_tenant", Purpose: "orders-feed"})
	require.NoError(t, err)
	r = e.do(http.MethodPost, verifyPath(signedIng.ID, rt), runtimeapi.VerifySignatureRequest{
		PayloadBase64: base64.StdEncoding.EncodeToString(wrongClientZip.Bytes()),
	})
	assert.Equal(t, http.StatusUnprocessableEntity, r.code, r.raw)
	assert.Contains(t, r.raw, "SIGNATURE_INVALID")
}
