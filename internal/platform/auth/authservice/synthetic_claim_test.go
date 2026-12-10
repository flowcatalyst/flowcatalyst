package authservice

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal"
)

func TestSyntheticClaim_OmittedForRealUser_EmittedForSyntheticUser(t *testing.T) {
	svc := NewWithSecret(Config{
		Issuer:    "https://platform.example.test",
		Audience:  "https://platform.example.test",
		SecretKey: "0123456789abcdef0123456789abcdef",
	})
	clientID := ids.ClientID("clt_SMOKECLIENT01")

	realUser := principal.NewUser("alice@example.test", principal.ScopeClient)
	realUser.ClientID = &clientID
	realUser.Name = "Alice"

	synUser := principal.NewUser("tester@smoke.example.test", principal.ScopeClient)
	synUser.ClientID = &clientID
	synUser.Name = "Smoke Tester"
	synUser.Synthetic = true

	// Real user: "synthetic" key must be omitted on the wire (both ID and access tokens).
	realIDTok, err := svc.GenerateIDToken(realUser, "oauth-client-1", nil)
	require.NoError(t, err)
	realIDPayload := decodeJWTPayload(t, realIDTok)
	_, hasKey := realIDPayload["synthetic"]
	assert.False(t, hasKey, "real user ID token must omit synthetic claim")

	realAccTok, err := svc.GenerateAccessToken(realUser)
	require.NoError(t, err)
	realAccPayload := decodeJWTPayload(t, realAccTok)
	_, hasKey = realAccPayload["synthetic"]
	assert.False(t, hasKey, "real user access token must omit synthetic claim")
	realAccClaims, err := svc.ValidateToken(realAccTok)
	require.NoError(t, err)
	assert.False(t, realAccClaims.Synthetic)

	// Synthetic user: "synthetic": true must be emitted on both ID and access tokens.
	synIDTok, err := svc.GenerateIDToken(synUser, "oauth-client-1", nil)
	require.NoError(t, err)
	synIDPayload := decodeJWTPayload(t, synIDTok)
	assert.Equal(t, true, synIDPayload["synthetic"])

	synAccTok, err := svc.GenerateAccessToken(synUser)
	require.NoError(t, err)
	synAccPayload := decodeJWTPayload(t, synAccTok)
	assert.Equal(t, true, synAccPayload["synthetic"])
	synAccClaims, err := svc.ValidateToken(synAccTok)
	require.NoError(t, err)
	assert.True(t, synAccClaims.Synthetic)
}
