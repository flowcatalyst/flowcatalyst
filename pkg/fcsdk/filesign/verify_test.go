package filesign

import (
	"bytes"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func signRawPayload(t *testing.T, signers []*SigningKey, payloadJSON []byte) []byte {
	t.Helper()
	signingInput := make([]byte, len(domainPrefix)+len(payloadJSON))
	copy(signingInput, domainPrefix)
	copy(signingInput[len(domainPrefix):], payloadJSON)

	sigs := make([]SignatureEntry, 0, len(signers))
	for _, sk := range signers {
		rawSig, err := sk.signMessage(signingInput)
		require.NoError(t, err)
		sigs = append(sigs, SignatureEntry{
			Alg: sk.Alg,
			KID: sk.KID,
			Sig: encodeB64(rawSig),
		})
	}
	env := Envelope{
		Version:          Version,
		PayloadCanonical: encodeB64(payloadJSON),
		Signatures:       sigs,
	}
	envBytes, err := json.Marshal(env)
	require.NoError(t, err)
	return envBytes
}

func TestVerifyEnvelope_MaxSignaturesAndDuplicateKID(t *testing.T) {
	t.Parallel()

	content := []byte("hello world")
	baseTime := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	// 16 distinct keys succeeds.
	signers16 := make([]*SigningKey, MaxSignatures)
	for i := range MaxSignatures {
		sk, err := GenerateEd25519Key(fmt.Sprintf("ed-%d", i))
		require.NoError(t, err)
		signers16[i] = sk
	}
	ks16, err := KeySetFromSigners(signers16...)
	require.NoError(t, err)

	_, env16, err := SignFile(signers16, "data.txt", "text/plain", bytes.NewReader(content), SignOptions{
		Issuer:   "https://issuer.example",
		IssuedAt: baseTime,
	})
	require.NoError(t, err)

	vm, err := VerifyEnvelope(t.Context(), ks16, env16, VerifyOptions{})
	require.NoError(t, err)
	assert.Len(t, vm.Signatures, MaxSignatures)

	// 17 signatures is rejected by both ParseEnvelope and VerifyEnvelope.
	extraKey, err := GenerateEd25519Key("ed-extra")
	require.NoError(t, err)
	signers17 := append(append([]*SigningKey(nil), signers16...), extraKey)
	_, env17, err := SignFile(signers17, "data.txt", "text/plain", bytes.NewReader(content), SignOptions{
		Issuer:   "https://issuer.example",
		IssuedAt: baseTime,
	})
	require.NoError(t, err)

	_, _, err = ParseEnvelope(env17)
	require.Error(t, err)
	assert.Equal(t, ReasonMalformed, ReasonOf(err))

	_, err = VerifyEnvelope(t.Context(), ks16, env17, VerifyOptions{})
	require.Error(t, err)
	assert.Equal(t, ReasonMalformed, ReasonOf(err))

	// Duplicate KID in signatures is rejected even if both signatures are valid.
	dupSigners := []*SigningKey{signers16[0], signers16[0]}
	_, dupEnv, err := SignFile(dupSigners, "data.txt", "text/plain", bytes.NewReader(content), SignOptions{
		Issuer:   "https://issuer.example",
		IssuedAt: baseTime,
	})
	require.NoError(t, err)

	_, err = VerifyEnvelope(t.Context(), ks16, dupEnv, VerifyOptions{})
	require.Error(t, err)
	assert.Equal(t, ReasonMalformed, ReasonOf(err))
	assert.Contains(t, err.Error(), "duplicate signature kid")
}

func TestVerifyEnvelope_StrictJSONPayloadValidation(t *testing.T) {
	t.Parallel()

	sk, err := GenerateEd25519Key("ed-strict")
	require.NoError(t, err)
	ks, err := KeySetFromSigners(sk)
	require.NoError(t, err)

	sum256 := sha256.Sum256([]byte("abc"))
	sum512 := sha512.Sum512([]byte("abc"))
	h256 := encodeB64(sum256[:])
	h512 := encodeB64(sum512[:])

	fileObj := fmt.Sprintf(`{"path":"a.txt","sha256":%q,"sha512":%q,"sizeBytes":3}`, h256, h512)

	tests := []struct {
		name    string
		payload string
		wantErr bool
	}{
		{
			name:    "valid_canonical_payload",
			payload: fmt.Sprintf(`{"version":"fc-file-sig/v1","issuer":"https://a.test","issuedAt":"2026-12-10T00:00:00Z","files":[%s],"metadata":{"env":"prod"}}`, fileObj),
			wantErr: false,
		},
		{
			name:    "duplicate_top_level_key",
			payload: fmt.Sprintf(`{"version":"fc-file-sig/v1","issuer":"https://a.test","issuer":"https://evil.test","issuedAt":"2026-12-10T00:00:00Z","files":[%s]}`, fileObj),
			wantErr: true,
		},
		{
			name:    "duplicate_file_entry_key",
			payload: fmt.Sprintf(`{"version":"fc-file-sig/v1","issuer":"https://a.test","issuedAt":"2026-12-10T00:00:00Z","files":[{"path":"a.txt","path":"b.txt","sha256":%q,"sha512":%q,"sizeBytes":3}]}`, h256, h512),
			wantErr: true,
		},
		{
			name:    "duplicate_metadata_key",
			payload: fmt.Sprintf(`{"version":"fc-file-sig/v1","issuer":"https://a.test","issuedAt":"2026-12-10T00:00:00Z","files":[%s],"metadata":{"k":"1","k":"2"}}`, fileObj),
			wantErr: true,
		},
		{
			name:    "case_variant_issuer_only",
			payload: fmt.Sprintf(`{"version":"fc-file-sig/v1","Issuer":"https://a.test","issuedAt":"2026-12-10T00:00:00Z","files":[%s]}`, fileObj),
			wantErr: true,
		},
		{
			name:    "case_variant_issuer_shadowing",
			payload: fmt.Sprintf(`{"version":"fc-file-sig/v1","issuer":"https://a.test","ISSUER":"https://evil.test","issuedAt":"2026-12-10T00:00:00Z","files":[%s]}`, fileObj),
			wantErr: true,
		},
		{
			name:    "case_variant_clientId",
			payload: fmt.Sprintf(`{"version":"fc-file-sig/v1","issuer":"https://a.test","issuedAt":"2026-12-10T00:00:00Z","ClientID":"clt_1","files":[%s]}`, fileObj),
			wantErr: true,
		},
		{
			name:    "case_variant_file_sha256",
			payload: fmt.Sprintf(`{"version":"fc-file-sig/v1","issuer":"https://a.test","issuedAt":"2026-12-10T00:00:00Z","files":[{"path":"a.txt","SHA256":%q,"sha512":%q,"sizeBytes":3}]}`, h256, h512),
			wantErr: true,
		},
		{
			name:    "trailing_json_value",
			payload: fmt.Sprintf(`{"version":"fc-file-sig/v1","issuer":"https://a.test","issuedAt":"2026-12-10T00:00:00Z","files":[%s]}{"extra":1}`, fileObj),
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			envBytes := signRawPayload(t, []*SigningKey{sk}, []byte(tc.payload))
			_, err := VerifyEnvelope(t.Context(), ks, envBytes, VerifyOptions{})
			if tc.wantErr {
				require.Error(t, err)
				assert.Equal(t, ReasonMalformed, ReasonOf(err))
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestVerifyEnvelope_MaxAge(t *testing.T) {
	t.Parallel()

	sk, err := GenerateEd25519Key("ed-age")
	require.NoError(t, err)
	ks, err := KeySetFromSigners(sk)
	require.NoError(t, err)

	issuedAt := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	_, envBytes, err := SignFile([]*SigningKey{sk}, "report.csv", "text/csv", bytes.NewReader([]byte("a,b\n")), SignOptions{
		Issuer:   "https://issuer.example",
		IssuedAt: issuedAt,
	})
	require.NoError(t, err)

	// Exact boundary: now.Sub(issuedAt) == MaxAge -> accepted.
	_, err = VerifyEnvelope(t.Context(), ks, envBytes, VerifyOptions{
		MaxAge: time.Hour,
		Now:    issuedAt.Add(time.Hour),
	})
	require.NoError(t, err)

	// 1 second past MaxAge -> rejected with ReasonManifestExpired.
	_, err = VerifyEnvelope(t.Context(), ks, envBytes, VerifyOptions{
		MaxAge: time.Hour,
		Now:    issuedAt.Add(time.Hour + time.Second),
	})
	require.Error(t, err)
	assert.Equal(t, ReasonManifestExpired, ReasonOf(err))

	// MaxAge == 0 disables age check even if manifest is years old.
	_, err = VerifyEnvelope(t.Context(), ks, envBytes, VerifyOptions{
		Now: issuedAt.Add(365 * 24 * time.Hour),
	})
	require.NoError(t, err)

	// Zero Now defaults to time.Now().UTC().
	_, freshEnv, err := SignFile([]*SigningKey{sk}, "fresh.csv", "text/csv", bytes.NewReader([]byte("x\n")), SignOptions{
		Issuer: "https://issuer.example",
	})
	require.NoError(t, err)
	_, err = VerifyEnvelope(t.Context(), ks, freshEnv, VerifyOptions{
		MaxAge: 5 * time.Minute,
	})
	require.NoError(t, err)
}
