//go:build integration

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/humatest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/audit"
	pfs "github.com/flowcatalyst/flowcatalyst-go/internal/platform/filesign"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apiroute"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httpcompat"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
	sdkfs "github.com/flowcatalyst/go-sdk/filesign"
	"github.com/flowcatalyst/go-sdk/usecase"
)

func TestAuditExport_HybridZipAndHeaders(t *testing.T) {
	pool := testpg.Pool(t)
	repo := audit.NewRepository(pool)

	sfx := strings.ToLower(tsid.GenerateUntyped())[5:]
	entity := "EXP" + sfx
	clientID := "clt_exp" + sfx[:8]
	require.NoError(t, repo.Insert(context.Background(), &audit.Log{
		ID: tsid.Generate(tsid.AuditLog), EntityType: entity, EntityID: "ent-1",
		Operation: "EXPORT_TEST", ClientID: &clientID, PerformedAt: time.Now().UTC(),
	}))

	ctx := testpg.WithAuth(context.Background(), &auth.AuthContext{
		PrincipalID:     "prn_anchor",
		Scope:           auth.ScopeAnchor,
		Permissions:     []string{viewPerm},
		AllApplications: true,
	})

	// 1. Without ExportSigner, requesting signed=true refuses cleanly.
	unsignedState := &State{Repo: repo}
	_, err := unsignedState.export(ctx, &exportInput{Format: "json", Signed: "true", EntityType: entity})
	require.Error(t, err)
	assert.Equal(t, "EXPORT_SIGNING_NOT_CONFIGURED", usecase.AsError(err).Code)

	// 2. With hybrid ExportSigner (Ed25519 + ML-DSA-65), both ZIP and JSON verify under PolicyHybrid.
	edKey, err := sdkfs.GenerateEd25519Key("aud-ed-1")
	require.NoError(t, err)
	edPEM, err := edKey.MarshalPrivateKeyPEM()
	require.NoError(t, err)
	pqKey, err := sdkfs.GenerateMLDSA65Key("aud-pq-1")
	require.NoError(t, err)
	pqPEM, err := pqKey.MarshalPrivateKeyPEM()
	require.NoError(t, err)

	signer, err := pfs.NewExportSigner(pfs.ExportSignerConfig{
		Issuer:          "https://fc.example.test",
		ClassicalKeyPEM: string(edPEM),
		ClassicalKeyID:  "aud-ed-1",
		MLDSAKeyPEM:     string(pqPEM),
		MLDSAKeyID:      "aud-pq-1",
	})
	require.NoError(t, err)
	signedState := &State{Repo: repo, ExportSigner: signer}

	// Signed ZIP bundle
	zipOut, err := signedState.export(ctx, &exportInput{Format: "zip", EntityType: entity, ClientIDs: clientID})
	require.NoError(t, err)
	assert.Equal(t, "application/zip", zipOut.ContentType)
	vm, err := sdkfs.VerifySignedZip(context.Background(), bytes.NewReader(zipOut.Body), int64(len(zipOut.Body)), signer.PublicKeySet(), sdkfs.VerifyOptions{
		Policy:           sdkfs.PolicyHybrid,
		ExpectedIssuer:   "https://fc.example.test",
		ExpectedClientID: clientID,
		ExpectedPurpose:  "audit-export",
	})
	require.NoError(t, err)
	assert.True(t, vm.Hybrid)
	require.Len(t, vm.Payload.Files, 1)
	assert.Equal(t, "audit-logs.json", vm.Payload.Files[0].Path)

	// Signed JSON response with HTTP headers
	jsonOut, err := signedState.export(ctx, &exportInput{Format: "json", EntityType: entity})
	require.NoError(t, err)
	assert.NotEmpty(t, jsonOut.ContentDigest)
	assert.NotEmpty(t, jsonOut.SignatureManifest)

	envBytes, err := sdkfs.ParseManifestHeader(jsonOut.SignatureManifest)
	require.NoError(t, err)
	vm2, err := sdkfs.VerifyFile(context.Background(), signer.PublicKeySet(), envBytes, "audit-logs.json", bytes.NewReader(jsonOut.Body), sdkfs.VerifyOptions{
		Policy:          sdkfs.PolicyHybrid,
		ExpectedIssuer:  "https://fc.example.test",
		ExpectedPurpose: "audit-export",
	})
	require.NoError(t, err)
	assert.True(t, vm2.Hybrid)

	var body AuditLogListResponse
	require.NoError(t, json.Unmarshal(jsonOut.Body, &body))
	require.Len(t, body.AuditLogs, 1)
	assert.False(t, body.HasMore)
	assert.Equal(t, "EXPORT_TEST", body.AuditLogs[0].Operation)
	assert.Equal(t, "false", vm2.Payload.Metadata["truncated"])
	assert.Equal(t, "1", vm2.Payload.Metadata["rowCount"])
}

func TestAuditExport_ClientAuthzLimitAndTruncation(t *testing.T) {
	pool := testpg.Pool(t)
	repo := audit.NewRepository(pool)

	sfx := strings.ToLower(tsid.GenerateUntyped())[5:]
	entity := "EXPSEC" + sfx
	clientA := "clt_a" + sfx[:8]
	clientB := "clt_b" + sfx[:8]
	baseTime := time.Now().UTC().Truncate(time.Millisecond)
	for i := range 3 {
		require.NoError(t, repo.Insert(context.Background(), &audit.Log{
			ID: tsid.Generate(tsid.AuditLog), EntityType: entity, EntityID: "ent-" + string(rune('1'+i)),
			Operation: "TRUNC_TEST", ClientID: &clientA, PerformedAt: baseTime.Add(time.Duration(i) * time.Second),
		}))
	}

	edKey, err := sdkfs.GenerateEd25519Key("aud-sec-1")
	require.NoError(t, err)
	edPEM, err := edKey.MarshalPrivateKeyPEM()
	require.NoError(t, err)
	signer, err := pfs.NewExportSigner(pfs.ExportSignerConfig{
		Issuer:          "https://fc.example.test",
		ClassicalKeyPEM: string(edPEM),
		ClassicalKeyID:  "aud-sec-1",
	})
	require.NoError(t, err)
	state := &State{Repo: repo, ExportSigner: signer}

	clientACtx := testpg.WithAuth(context.Background(), &auth.AuthContext{
		PrincipalID:     "prn_client_a",
		Scope:           auth.ScopeClient,
		Clients:         []string{clientA},
		Permissions:     []string{viewPerm},
		AllApplications: true,
	})

	// 1. Client-scoped caller requesting an unauthorized clientId gets 403 Forbidden (never mints a manifest).
	_, err = state.export(clientACtx, &exportInput{Format: "zip", EntityType: entity, ClientIDs: clientB})
	require.Error(t, err)
	assert.Equal(t, http.StatusForbidden, httperror.Status(err))

	_, err = state.export(clientACtx, &exportInput{Format: "json", EntityType: entity, ClientIDs: clientA + "," + clientB})
	require.Error(t, err)
	assert.Equal(t, http.StatusForbidden, httperror.Status(err))

	// 2. Client-scoped caller requesting its own clientId succeeds, and truncation sets hasMore=true & metadata truncated="true".
	truncOut, err := state.export(clientACtx, &exportInput{Format: "json", EntityType: entity, ClientIDs: clientA, Limit: 2})
	require.NoError(t, err)
	var truncBody AuditLogListResponse
	require.NoError(t, json.Unmarshal(truncOut.Body, &truncBody))
	assert.Len(t, truncBody.AuditLogs, 2)
	assert.True(t, truncBody.HasMore)

	envBytes, err := sdkfs.ParseManifestHeader(truncOut.SignatureManifest)
	require.NoError(t, err)
	vm, err := sdkfs.VerifyFile(context.Background(), signer.PublicKeySet(), envBytes, "audit-logs.json", bytes.NewReader(truncOut.Body), sdkfs.VerifyOptions{
		ExpectedClientID: clientA,
		ExpectedPurpose:  "audit-export",
	})
	require.NoError(t, err)
	assert.Equal(t, "2", vm.Payload.Metadata["rowCount"])
	assert.Equal(t, "true", vm.Payload.Metadata["truncated"])

	// 3. Exact limit (3 rows with limit=3) reports hasMore=false and truncated="false".
	exactOut, err := state.export(clientACtx, &exportInput{Format: "json", EntityType: entity, ClientIDs: clientA, Limit: 3})
	require.NoError(t, err)
	var exactBody AuditLogListResponse
	require.NoError(t, json.Unmarshal(exactOut.Body, &exactBody))
	assert.Len(t, exactBody.AuditLogs, 3)
	assert.False(t, exactBody.HasMore)

	exactEnv, err := sdkfs.ParseManifestHeader(exactOut.SignatureManifest)
	require.NoError(t, err)
	vmExact, err := sdkfs.VerifyFile(context.Background(), signer.PublicKeySet(), exactEnv, "audit-logs.json", bytes.NewReader(exactOut.Body), sdkfs.VerifyOptions{
		ExpectedClientID: clientA,
		ExpectedPurpose:  "audit-export",
	})
	require.NoError(t, err)
	assert.Equal(t, "false", vmExact.Payload.Metadata["truncated"])

	// 4. Invalid limits (< 1 or > 10000) return 400 INVALID_LIMIT instead of silently defaulting.
	for _, bad := range []int{-1, 10001} {
		_, err = state.export(clientACtx, &exportInput{Format: "json", EntityType: entity, Limit: bad})
		require.Error(t, err)
		assert.Equal(t, http.StatusBadRequest, httperror.Status(err))
		assert.Equal(t, "INVALID_LIMIT", usecase.AsError(err).Code)
	}

	// 5. Explicit ?limit=0 over HTTP is also rejected with 400 INVALID_LIMIT.
	httpcompat.Init()
	_, testAPI := humatest.New(t, apiroute.PlatformAPIConfig("test", "dev"))
	testAPI.UseMiddleware(func(hctx huma.Context, next func(huma.Context)) {
		next(huma.WithContext(hctx, auth.WithContext(hctx.Context(), &auth.AuthContext{
			PrincipalID:     "prn_client_a",
			Scope:           auth.ScopeClient,
			Clients:         []string{clientA},
			Permissions:     []string{viewPerm},
			AllApplications: true,
		})))
	})
	Register(testAPI, state)
	rec := testAPI.Get("/api/audit-logs/export?format=json&limit=0&entityType=" + entity)
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "INVALID_LIMIT")
}
