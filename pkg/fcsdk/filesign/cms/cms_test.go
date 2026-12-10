package cms

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"math/big"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var oidData = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 1}

func newTestCA(t *testing.T, now time.Time) (*x509.Certificate, *ecdsa.PrivateKey, *x509.CertPool) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Test Partner Root CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &caKey.PublicKey, caKey)
	require.NoError(t, err)
	caCert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	return caCert, caKey, pool
}

func issueLeafCert(
	t *testing.T,
	caCert *x509.Certificate,
	caKey crypto.Signer,
	pub crypto.PublicKey,
	cn string,
	serial int64,
	keyUsage x509.KeyUsage,
	now time.Time,
) *x509.Certificate {
	t.Helper()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     keyUsage,
	}
	parent := caCert
	signer := caKey
	if parent == nil {
		parent = tmpl
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, pub, signer)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return cert
}

func buildDetachedCMS(
	t *testing.T,
	signerCert *x509.Certificate,
	digestOID asn1.ObjectIdentifier,
	sigAlg pkix.AlgorithmIdentifier,
	sigBytes []byte,
	sidRaw *asn1.RawValue,
) []byte {
	t.Helper()
	var sid asn1.RawValue
	if sidRaw != nil {
		sid = *sidRaw
	} else {
		iasDER, err := asn1.Marshal(issuerAndSerial{
			Issuer:       asn1.RawValue{FullBytes: signerCert.RawIssuer},
			SerialNumber: signerCert.SerialNumber,
		})
		require.NoError(t, err)
		sid = asn1.RawValue{FullBytes: iasDER}
	}

	sd := signedData{
		Version:          1,
		DigestAlgorithms: []pkix.AlgorithmIdentifier{{Algorithm: digestOID}},
		EncapContentInfo: encapContentInfo{EContentType: oidData},
		Certificates: asn1.RawValue{
			Class:      asn1.ClassContextSpecific,
			Tag:        0,
			IsCompound: true,
			Bytes:      signerCert.Raw,
		},
		SignerInfos: []signerInfo{
			{
				Version:            1,
				SID:                sid,
				DigestAlgorithm:    pkix.AlgorithmIdentifier{Algorithm: digestOID},
				SignatureAlgorithm: sigAlg,
				Signature:          sigBytes,
			},
		},
	}
	sdDER, err := asn1.Marshal(sd)
	require.NoError(t, err)
	ci := contentInfo{
		ContentType: oidSignedData,
		Content: asn1.RawValue{
			Class:      asn1.ClassContextSpecific,
			Tag:        0,
			IsCompound: true,
			Bytes:      sdDER,
		},
	}
	out, err := asn1.Marshal(ci)
	require.NoError(t, err)
	return out
}

func TestVerifyCertTrust_CAKeyUsageEnforcement(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	caCert, caKey, roots := newTestCA(t, now)
	payload := []byte("invoice payload")
	sum := sha256.Sum256(payload)

	cases := []struct {
		name       string
		keyUsage   x509.KeyUsage
		wantReason string
	}{
		{name: "digital_signature_allowed", keyUsage: x509.KeyUsageDigitalSignature, wantReason: ""},
		{name: "content_commitment_allowed", keyUsage: x509.KeyUsageContentCommitment, wantReason: ""},
		{name: "omitted_key_usage_allowed", keyUsage: 0, wantReason: ""},
		{name: "encryption_only_rejected", keyUsage: x509.KeyUsageKeyEncipherment, wantReason: ReasonUntrustedSigner},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			require.NoError(t, err)
			leafCert := issueLeafCert(t, caCert, caKey, &leafKey.PublicKey, tc.name, int64(100+i), tc.keyUsage, now)

			sig, err := ecdsa.SignASN1(rand.Reader, leafKey, sum[:])
			require.NoError(t, err)
			cmsDER := buildDetachedCMS(t, leafCert, oidSHA256, pkix.AlgorithmIdentifier{Algorithm: oidECDSAWithSHA256}, sig, nil)

			_, err = VerifyDetached(cmsDER, bytes.NewReader(payload), VerifyOptions{
				Roots:      roots,
				VerifyTime: now,
			})
			if tc.wantReason == "" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				assert.Equal(t, tc.wantReason, ReasonOf(err))
			}
		})
	}
}

func TestVerifyDetached_ECDSACurveStrength(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	payload := []byte("ecdsa curve test")
	sum := sha256.Sum256(payload)

	// P-224 must be rejected with ReasonUnsupportedAlg.
	p224Key, err := ecdsa.GenerateKey(elliptic.P224(), rand.Reader)
	require.NoError(t, err)
	p224Cert := issueLeafCert(t, nil, p224Key, &p224Key.PublicKey, "p224-signer", 201, x509.KeyUsageDigitalSignature, now)
	p224Sig, err := ecdsa.SignASN1(rand.Reader, p224Key, sum[:])
	require.NoError(t, err)
	p224CMS := buildDetachedCMS(t, p224Cert, oidSHA256, pkix.AlgorithmIdentifier{Algorithm: oidECDSAWithSHA256}, p224Sig, nil)

	_, err = VerifyDetached(p224CMS, bytes.NewReader(payload), VerifyOptions{
		PinnedCerts: []*x509.Certificate{p224Cert},
		VerifyTime:  now,
	})
	require.Error(t, err)
	assert.Equal(t, ReasonUnsupportedAlg, ReasonOf(err))

	// P-384 must be accepted.
	p384Key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)
	p384Cert := issueLeafCert(t, nil, p384Key, &p384Key.PublicKey, "p384-signer", 202, x509.KeyUsageDigitalSignature, now)
	p384Sig, err := ecdsa.SignASN1(rand.Reader, p384Key, sum[:])
	require.NoError(t, err)
	p384CMS := buildDetachedCMS(t, p384Cert, oidSHA256, pkix.AlgorithmIdentifier{Algorithm: oidECDSAWithSHA256}, p384Sig, nil)

	v, err := VerifyDetached(p384CMS, bytes.NewReader(payload), VerifyOptions{
		PinnedCerts: []*x509.Certificate{p384Cert},
		VerifyTime:  now,
	})
	require.NoError(t, err)
	assert.Equal(t, "ECDSA", v.SignatureAlg)
}

func TestVerifyDetached_RSAPSSParameterValidation(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	cert := issueLeafCert(t, nil, rsaKey, &rsaKey.PublicKey, "pss-signer", 301, x509.KeyUsageDigitalSignature, now)

	payload := []byte("rsa-pss payload")
	sum := sha256.Sum256(payload)
	sig, err := rsa.SignPSS(rand.Reader, rsaKey, crypto.SHA256, sum[:], &rsa.PSSOptions{
		SaltLength: rsa.PSSSaltLengthEqualsHash,
		Hash:       crypto.SHA256,
	})
	require.NoError(t, err)

	sha256AlgDER, err := asn1.Marshal(pkix.AlgorithmIdentifier{Algorithm: oidSHA256})
	require.NoError(t, err)
	sha384AlgDER, err := asn1.Marshal(pkix.AlgorithmIdentifier{Algorithm: oidSHA384})
	require.NoError(t, err)

	makePSSSigAlg := func(params pssParameters) pkix.AlgorithmIdentifier {
		raw, err := asn1.Marshal(params)
		require.NoError(t, err)
		return pkix.AlgorithmIdentifier{
			Algorithm:  oidRSASSAPSS,
			Parameters: asn1.RawValue{FullBytes: raw},
		}
	}

	tests := []struct {
		name       string
		params     pssParameters
		wantReason string
	}{
		{
			name: "valid_mgf1_sha256_default_trailer",
			params: pssParameters{
				HashAlgorithm: pkix.AlgorithmIdentifier{Algorithm: oidSHA256},
				MaskGenAlgorithm: pkix.AlgorithmIdentifier{
					Algorithm:  oidMGF1,
					Parameters: asn1.RawValue{FullBytes: sha256AlgDER},
				},
				SaltLength:   32,
				TrailerField: 1,
			},
			wantReason: "",
		},
		{
			name: "mismatched_mgf1_hash_rejected",
			params: pssParameters{
				HashAlgorithm: pkix.AlgorithmIdentifier{Algorithm: oidSHA256},
				MaskGenAlgorithm: pkix.AlgorithmIdentifier{
					Algorithm:  oidMGF1,
					Parameters: asn1.RawValue{FullBytes: sha384AlgDER},
				},
				SaltLength:   32,
				TrailerField: 1,
			},
			wantReason: ReasonUnsupportedAlg,
		},
		{
			name: "non_mgf1_oid_rejected",
			params: pssParameters{
				HashAlgorithm: pkix.AlgorithmIdentifier{Algorithm: oidSHA256},
				MaskGenAlgorithm: pkix.AlgorithmIdentifier{
					Algorithm:  oidSHA256, // wrong OID
					Parameters: asn1.RawValue{FullBytes: sha256AlgDER},
				},
				SaltLength:   32,
				TrailerField: 1,
			},
			wantReason: ReasonUnsupportedAlg,
		},
		{
			name: "invalid_trailer_field_rejected",
			params: pssParameters{
				HashAlgorithm: pkix.AlgorithmIdentifier{Algorithm: oidSHA256},
				MaskGenAlgorithm: pkix.AlgorithmIdentifier{
					Algorithm:  oidMGF1,
					Parameters: asn1.RawValue{FullBytes: sha256AlgDER},
				},
				SaltLength:   32,
				TrailerField: 2,
			},
			wantReason: ReasonUnsupportedAlg,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cmsDER := buildDetachedCMS(t, cert, oidSHA256, makePSSSigAlg(tc.params), sig, nil)
			v, err := VerifyDetached(cmsDER, bytes.NewReader(payload), VerifyOptions{
				PinnedCerts: []*x509.Certificate{cert},
				VerifyTime:  now,
			})
			if tc.wantReason == "" {
				require.NoError(t, err)
				assert.Equal(t, "RSASSA-PSS", v.SignatureAlg)
			} else {
				require.Error(t, err)
				assert.Equal(t, tc.wantReason, ReasonOf(err))
			}
		})
	}
}

func TestMatchSignerCert_RejectsTrailingBytes(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	cert := issueLeafCert(t, nil, key, &key.PublicKey, "trailing-sid", 401, x509.KeyUsageDigitalSignature, now)

	iasDER, err := asn1.Marshal(issuerAndSerial{
		Issuer:       asn1.RawValue{FullBytes: cert.RawIssuer},
		SerialNumber: cert.SerialNumber,
	})
	require.NoError(t, err)

	// Valid SID succeeds.
	got, err := matchSignerCert(asn1.RawValue{FullBytes: iasDER}, []*x509.Certificate{cert})
	require.NoError(t, err)
	assert.True(t, got.Equal(cert))

	// Appending trailing bytes inside FullBytes must be rejected with ReasonMalformed.
	corrupted := append(append([]byte(nil), iasDER...), 0x05, 0x00)
	_, err = matchSignerCert(asn1.RawValue{FullBytes: corrupted}, []*x509.Certificate{cert})
	require.Error(t, err)
	assert.Equal(t, ReasonMalformed, ReasonOf(err))
}

func TestDecodeEnvelopeBytes_PreservesTrailingWhitespaceInRawDER(t *testing.T) {
	t.Parallel()
	// Raw DER SEQUENCE whose final payload byte is 0x20 (' ') or 0x0a ('\n').
	for _, tail := range []byte{0x09, 0x0a, 0x0d, 0x20} {
		rawDER := []byte{0x30, 0x03, 0x04, 0x01, tail}
		got, err := decodeEnvelopeBytes(rawDER)
		require.NoError(t, err)
		assert.Equal(t, rawDER, got)
	}
}
