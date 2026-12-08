package operations_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/credentialpublish"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// validate runs the create and update validation of a command that sets the
// two algorithm fields to idAlg and accessAlg (nil = unchanged).
func validateAlgs(algs auth.SigningAlgs, idAlg, accessAlg *string) (create, update error) {
	ctx := context.Background()
	create = operations.CreateOAuthClient(nil, credentialpublish.Config{}, algs).Validate(ctx, operations.CreateOAuthClientCommand{
		ClientName: "C", ClientType: "PUBLIC", IDTokenSignedResponseAlg: idAlg, AccessTokenSignedResponseAlg: accessAlg,
	})
	update = operations.UpdateOAuthClient(nil, algs).Validate(ctx, operations.UpdateOAuthClientCommand{
		ID: "oac_1", IDTokenSignedResponseAlg: idAlg, AccessTokenSignedResponseAlg: accessAlg,
	})
	return create, update
}

func requireNotEnabled(t *testing.T, err error) {
	t.Helper()
	var ue *usecase.Error
	require.True(t, errors.As(err, &ue), "got %v", err)
	assert.Equal(t, "SIGNING_ALG_NOT_ENABLED", ue.Code)
	assert.Equal(t, "ML-DSA-65 is not enabled on this platform (FC_JWT_MLDSA_ENABLED)", ue.Message)
	assert.Equal(t, usecase.KindValidation, ue.Kind)
}

func TestOAuthClientRefusesMLDSA65WhileNotEnabled(t *testing.T) {
	off := auth.SigningAlgs{}
	for name, fields := range map[string][2]*string{
		"id token":     {new("ML-DSA-65"), nil},
		"access token": {nil, new("ML-DSA-65")},
		"both":         {new("ML-DSA-65"), new("ML-DSA-65")},
	} {
		t.Run(name, func(t *testing.T) {
			c, u := validateAlgs(off, fields[0], fields[1])
			requireNotEnabled(t, c)
			requireNotEnabled(t, u)
		})
	}
}

func TestOAuthClientAcceptsMLDSA65WhenEnabled(t *testing.T) {
	on := auth.SigningAlgs{MLDSA65: true}
	for name, fields := range map[string][2]*string{
		"id token":     {new("ML-DSA-65"), nil},
		"access token": {nil, new("ML-DSA-65")},
	} {
		t.Run(name, func(t *testing.T) {
			c, u := validateAlgs(on, fields[0], fields[1])
			assert.NoError(t, c)
			assert.NoError(t, u)
		})
	}
}

func TestOAuthClientOtherAlgsUnaffectedWhileNotEnabled(t *testing.T) {
	off := auth.SigningAlgs{}
	for name, fields := range map[string][2]*string{
		"nil":          {nil, nil},
		"empty":        {new(""), new("")},
		"RS256":        {new("RS256"), new("RS256")},
		"EdDSA (ID)":   {new("EdDSA"), nil},
		"ID only RS":   {new("RS256"), nil},
		"access RS256": {nil, new("RS256")},
	} {
		t.Run(name, func(t *testing.T) {
			c, u := validateAlgs(off, fields[0], fields[1])
			assert.NoError(t, c)
			assert.NoError(t, u)
		})
	}
}

// The static enum check runs first: an unknown value keeps its own code.
func TestOAuthClientUnknownAlgKeepsItsCodeWhileNotEnabled(t *testing.T) {
	c, _ := validateAlgs(auth.SigningAlgs{}, new("HS256"), nil)
	var ue *usecase.Error
	require.True(t, errors.As(c, &ue))
	assert.Equal(t, "INVALID_ID_TOKEN_SIGNING_ALG", ue.Code)
}

func TestSigningAlgsAllows(t *testing.T) {
	assert.False(t, auth.SigningAlgs{}.Allows("ML-DSA-65"))
	assert.True(t, auth.SigningAlgs{MLDSA65: true}.Allows("ML-DSA-65"))
	for _, a := range []string{"", "RS256", "EdDSA"} {
		assert.True(t, auth.SigningAlgs{}.Allows(a), a)
	}
}
