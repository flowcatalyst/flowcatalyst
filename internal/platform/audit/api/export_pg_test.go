//go:build integration

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/audit"
	pfs "github.com/flowcatalyst/flowcatalyst-go/internal/platform/filesign"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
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
	assert.Equal(t, "EXPORT_TEST", body.AuditLogs[0].Operation)
}
