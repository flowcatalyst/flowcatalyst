// Package filesign wires file-signature verification (fc-file-sig/v1, SAP CMS/PKCS#7,
// and OpenPGP) and opt-in platform export signing into FlowCatalyst.
package filesign

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/filesign/pgp"
	sdkfs "github.com/flowcatalyst/go-sdk/filesign"
	"github.com/flowcatalyst/go-sdk/filesign/cms"
)

// Supported inbound verification formats.
const (
	FormatFCSigV1 = "fcsig-v1"
	FormatCMS     = "cms"
	FormatPGP     = "pgp"
)

// VerifyRequest describes an inbound file/payload and its verification parameters.
type VerifyRequest struct {
	// Format is one of FormatFCSigV1, FormatCMS, or FormatPGP.
	Format string
	// Policy applies to FormatFCSigV1: "classical" (default), "hybrid", or "pq".
	Policy string
	// Attached indicates a self-contained bundle:
	//   - fcsig-v1: signed ZIP bundle carrying META-INF/signature.fcsig.json
	//   - cms:      attached .p7m (CMS SignedData with encapsulated content)
	//   - pgp:      inline clearsigned or binary-signed OpenPGP message
	Attached bool

	// Payload is the raw file bytes (or the signed ZIP / attached .p7m / inline PGP bytes when Attached is true).
	Payload []byte
	// Signature is the detached signature (.fcsig.json, .p7s, or .asc/.sig) when Attached is false.
	Signature []byte
	// Filename is the expected manifest file path for detached fcsig-v1 verification (optional; defaults to single-file match when empty).
	Filename string

	// TrustMaterial holds the trusted verification key/certificate material:
	//   - fcsig-v1: JWKS JSON bytes (optional if KeySource is provided)
	//   - cms:      PEM-encoded pinned signer certificate(s) or trusted CA chain
	//   - pgp:      ASCII-armored or binary OpenPGP public key(s)
	TrustMaterial []byte
	// KeySource is an optional pre-built KeySource (e.g. cached JWKS fetcher) for fcsig-v1.
	// If nil, TrustMaterial is parsed as JWKS JSON.
	KeySource sdkfs.KeySource

	// Optional claims / pinning / legacy options.
	ExpectedIssuer   string
	ExpectedClientID string
	ExpectedPurpose  string
	PinFingerprint   string // SHA-256 hex cert fingerprint (CMS) or 40-char uppercase hex fingerprint (PGP)
	TrustAsCA        bool   // CMS: treat TrustMaterial as CA roots rather than pinned leaf cert(s)
	AllowLegacySHA1  bool   // CMS/PGP: opt-in for legacy SHA-1 signatures (default false)
	Now              time.Time
}

// VerifyResult is the format-neutral outcome of a successful inbound signature verification.
type VerifyResult struct {
	Format         string
	Hybrid         bool
	SignerIdentity string
	Algorithms     []string
	// Content holds the extracted verified payload for attached CMS (.p7m) and inline PGP.
	Content []byte
	// Manifest is populated for FormatFCSigV1.
	Manifest *sdkfs.VerifiedManifest
	// CMS is populated for FormatCMS.
	CMS *cms.Verified
	// PGP is populated for FormatPGP.
	PGP *pgp.Verified
}

// Verify dispatches inbound file-signature verification for fc-file-sig/v1, SAP CMS/PKCS#7, and OpenPGP.
func Verify(ctx context.Context, req VerifyRequest) (*VerifyResult, error) {
	switch strings.ToLower(strings.TrimSpace(req.Format)) {
	case FormatFCSigV1:
		return verifyFCSig(ctx, req)
	case FormatCMS:
		return verifyCMS(req)
	case FormatPGP:
		return verifyPGP(req)
	default:
		return nil, &sdkfs.VerificationError{
			Reason: sdkfs.ReasonMalformed,
			Detail: fmt.Sprintf("unsupported signature format %q", req.Format),
		}
	}
}

func verifyFCSig(ctx context.Context, req VerifyRequest) (*VerifyResult, error) {
	policy, err := sdkfs.ParsePolicy(req.Policy)
	if err != nil {
		return nil, err
	}
	ks := req.KeySource
	if ks == nil {
		if len(req.TrustMaterial) == 0 {
			return nil, &sdkfs.VerificationError{Reason: sdkfs.ReasonMalformed, Detail: "fcsig-v1 requires TrustMaterial (JWKS JSON) or KeySource"}
		}
		parsed, parseErr := sdkfs.ParseJWKS(req.TrustMaterial)
		if parseErr != nil {
			return nil, parseErr
		}
		ks = parsed
	}
	opts := sdkfs.VerifyOptions{
		Policy:           policy,
		ExpectedIssuer:   req.ExpectedIssuer,
		ExpectedClientID: req.ExpectedClientID,
		ExpectedPurpose:  req.ExpectedPurpose,
	}

	var vm *sdkfs.VerifiedManifest
	if req.Attached {
		vm, err = sdkfs.VerifySignedZip(ctx, bytes.NewReader(req.Payload), int64(len(req.Payload)), ks, opts)
	} else {
		vm, err = sdkfs.VerifyFile(ctx, ks, req.Signature, req.Filename, bytes.NewReader(req.Payload), opts)
	}
	if err != nil {
		return nil, err
	}
	algs := make([]string, 0, len(vm.Signatures))
	for _, s := range vm.Signatures {
		algs = append(algs, s.Alg)
	}
	return &VerifyResult{
		Format:         FormatFCSigV1,
		Hybrid:         vm.Hybrid,
		SignerIdentity: vm.Payload.Issuer,
		Algorithms:     algs,
		Manifest:       vm,
	}, nil
}

func verifyCMS(req VerifyRequest) (*VerifyResult, error) {
	if len(req.TrustMaterial) == 0 {
		return nil, &cms.VerificationError{Reason: cms.ReasonNoTrustAnchor, Detail: "cms verification requires PEM trust material"}
	}
	certs, err := cms.ParseCertificatesPEM(req.TrustMaterial)
	if err != nil {
		return nil, &cms.VerificationError{Reason: cms.ReasonMalformed, Detail: err.Error()}
	}
	opts := cms.VerifyOptions{
		VerifyTime:      req.Now,
		AllowLegacySHA1: req.AllowLegacySHA1,
	}
	if req.PinFingerprint != "" {
		opts.AllowedCertSHA256 = []string{req.PinFingerprint}
	}
	if req.TrustAsCA {
		pool := x509.NewCertPool()
		for _, c := range certs {
			pool.AddCert(c)
		}
		opts.Roots = pool
	} else {
		opts.PinnedCerts = certs
	}

	var (
		res     *cms.Verified
		content []byte
	)
	if req.Attached {
		res, content, err = cms.VerifyAttached(req.Payload, opts)
	} else {
		res, err = cms.VerifyDetached(req.Signature, bytes.NewReader(req.Payload), opts)
	}
	if err != nil {
		return nil, err
	}
	ident := ""
	if res.Signer != nil {
		ident = res.Signer.Subject.String()
	}
	return &VerifyResult{
		Format:         FormatCMS,
		SignerIdentity: ident,
		Algorithms:     []string{res.SignatureAlg + "+" + res.DigestAlg},
		Content:        content,
		CMS:            res,
	}, nil
}

func verifyPGP(req VerifyRequest) (*VerifyResult, error) {
	if len(req.TrustMaterial) == 0 {
		return nil, &pgp.VerificationError{Reason: pgp.ReasonNoTrustAnchor, Detail: "pgp verification requires public keyring"}
	}
	kr, err := pgp.ParseKeyRing(req.TrustMaterial)
	if err != nil {
		return nil, &pgp.VerificationError{Reason: pgp.ReasonMalformed, Detail: err.Error()}
	}
	opts := pgp.VerifyOptions{
		KeyRing:         kr,
		VerifyTime:      req.Now,
		AllowLegacySHA1: req.AllowLegacySHA1,
	}
	if req.PinFingerprint != "" {
		opts.AllowedFingerprints = []string{req.PinFingerprint}
	}
	var (
		res     *pgp.Verified
		content []byte
	)
	if req.Attached {
		res, content, err = pgp.VerifyInline(req.Payload, opts)
	} else {
		res, err = pgp.VerifyDetached(req.Signature, bytes.NewReader(req.Payload), opts)
	}
	if err != nil {
		return nil, err
	}
	ident := res.Fingerprint
	if len(res.Identities) > 0 {
		ident = res.Identities[0] + " (" + res.Fingerprint + ")"
	}
	return &VerifyResult{
		Format:         FormatPGP,
		SignerIdentity: ident,
		Algorithms:     []string{"OpenPGP"},
		Content:        content,
		PGP:            res,
	}, nil
}

// IsSignatureError reports whether err is a structured signature refusal across any format.
func IsSignatureError(err error) bool {
	if _, ok := errors.AsType[*sdkfs.VerificationError](err); ok {
		return true
	}
	if _, ok := errors.AsType[*cms.VerificationError](err); ok {
		return true
	}
	if _, ok := errors.AsType[*pgp.VerificationError](err); ok {
		return true
	}
	return false
}
