package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/jwtkeys"
)

func TestRotateRefusesMLDSAWhenNotEnabled(t *testing.T) {
	err := checkRotateAlg(jwtkeys.MLDSA65, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "FC_JWT_MLDSA_ENABLED")

	assert.NoError(t, checkRotateAlg(jwtkeys.MLDSA65, true))
	for _, alg := range []string{jwtkeys.RS256, jwtkeys.EdDSA, jwtkeys.HS256} {
		assert.NoError(t, checkRotateAlg(alg, false), alg)
	}
}

func TestSigningKeysPolicyKeepsMLDSAOnlyWhenEnabled(t *testing.T) {
	assert.NotContains(t, signingKeysPolicy(false).Algs, jwtkeys.MLDSA65)
	assert.Contains(t, signingKeysPolicy(true).Algs, jwtkeys.MLDSA65)
	assert.Len(t, signingKeysPolicy(false).Algs, 3)
}
