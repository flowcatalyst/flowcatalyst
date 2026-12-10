package filesign

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseManifestHeader_ChecksLengthBeforeDecoding(t *testing.T) {
	t.Parallel()

	maxEncoded := base64.RawURLEncoding.EncodedLen(MaxEnvelopeBytes)

	// Invalid base64 characters exceeding the encoded limit must fail with ReasonEnvelopeTooLarge
	// rather than ReasonMalformed, proving the length bound runs before base64 decoding.
	oversizedInvalid := strings.Repeat("!", maxEncoded+1)
	_, err := ParseManifestHeader(oversizedInvalid)
	require.Error(t, err)
	assert.Equal(t, ReasonEnvelopeTooLarge, ReasonOf(err))

	// Valid base64url at the exact MaxEnvelopeBytes boundary succeeds.
	exactPayload := make([]byte, MaxEnvelopeBytes)
	for i := range exactPayload {
		exactPayload[i] = 'a'
	}
	got, err := ParseManifestHeader(encodeB64(exactPayload))
	require.NoError(t, err)
	assert.Equal(t, exactPayload, got)

	// One byte over MaxEnvelopeBytes fails with ReasonEnvelopeTooLarge.
	tooBig := make([]byte, MaxEnvelopeBytes+1)
	_, err = ParseManifestHeader(encodeB64(tooBig))
	require.Error(t, err)
	assert.Equal(t, ReasonEnvelopeTooLarge, ReasonOf(err))
}
