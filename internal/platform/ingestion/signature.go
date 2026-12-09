package ingestion

import (
	"regexp"
	"strings"
)

// Supported inbound payload/file signature formats on an ingestion definition.
const (
	SigFormatFCSigV1 = "fcsig-v1"
	SigFormatCMS     = "cms"
	SigFormatPGP     = "pgp"
)

// Signature policies for fc-file-sig/v1 verification.
const (
	SigPolicyClassical = "classical"
	SigPolicyHybrid    = "hybrid"
	SigPolicyPQ        = "pq"
)

var (
	detachedSuffixPattern = regexp.MustCompile(`^\.[A-Za-z0-9._-]{1,32}$`)
	hexSHA256Pattern      = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
	hexPGPFingerprint     = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)
)

// SignatureVerification requires inbound payloads or files to carry a valid
// cryptographic signature before the runtime splits or dispatches them.
// Supports fc-file-sig/v1 (classical EdDSA/RS256 and opt-in ML-DSA-65 hybrid),
// SAP SSF/STRUST CMS/PKCS#7 (.p7s/.p7m), and OpenPGP (.asc/.sig/inline).
type SignatureVerification struct {
	// Format is the signature format: fcsig-v1, cms (SAP PKCS#7), or pgp (OpenPGP).
	Format string `json:"format" enum:"fcsig-v1,cms,pgp" doc:"Signature format: fcsig-v1, cms (SAP SSF/STRUST PKCS#7), or pgp (OpenPGP)"`
	// Policy applies to fcsig-v1: classical (default), hybrid (classical + ML-DSA-65), or pq.
	Policy string `json:"policy,omitempty" enum:"classical,hybrid,pq" doc:"fcsig-v1 algorithm policy: classical (default), hybrid (classical + ML-DSA-65), or pq"`
	// Attached indicates a self-contained signed bundle: signed ZIP (fcsig-v1), .p7m (cms), or inline signed message (pgp).
	Attached bool `json:"attached,omitempty" doc:"True for self-contained signed bundles (signed ZIP for fcsig-v1, .p7m for cms, inline message for pgp); false for detached sidecars"`
	// DetachedSuffix names the sidecar file suffix on file sources when Attached is false (e.g. .p7s, .fcsig.json, .asc).
	DetachedSuffix string `json:"detachedSuffix,omitempty" doc:"Detached signature file suffix for file sources when attached is false (e.g. .p7s, .fcsig.json, .asc)"`
	// JWKSURL is an optional https URL for fcsig-v1 public keys (e.g. https://partner.example/.well-known/file-signing-keys.json).
	JWKSURL string `json:"jwksUrl,omitempty" doc:"JWKS URL for fcsig-v1 verification (https)"`
	// TrustSecret names a secret in the ingestion's client secrets section holding static trust material
	// (JWKS JSON for fcsig-v1, PEM cert/CA for cms, or armored public keyring for pgp).
	TrustSecret *SecretRef `json:"trustSecret,omitempty" doc:"Bound secret holding trust material (JWKS JSON for fcsig-v1, PEM cert/CA for cms, armored keyring for pgp)"`
	// TrustAsCA (cms only) treats TrustSecret PEM certificates as CA roots rather than pinned leaf certificates.
	TrustAsCA bool `json:"trustAsCa,omitempty" doc:"For cms: treat trustSecret PEM as CA roots instead of pinned leaf certificates"`
	// PinFingerprint optionally pins a leaf cert SHA-256 hex fingerprint (64 hex chars, cms) or OpenPGP primary fingerprint (40 hex chars, pgp).
	PinFingerprint string `json:"pinFingerprint,omitempty" doc:"Optional signer fingerprint pin (64-char SHA-256 hex for cms, 40-char hex for pgp)"`
	// ExpectedIssuer optionally pins the manifest issuer claim (fcsig-v1 only).
	ExpectedIssuer string `json:"expectedIssuer,omitempty" doc:"For fcsig-v1: required manifest issuer claim"`
	// ExpectedPurpose optionally pins the manifest purpose claim (fcsig-v1 only).
	ExpectedPurpose string `json:"expectedPurpose,omitempty" doc:"For fcsig-v1: required manifest purpose claim"`
	// AllowLegacySHA1 permits SHA-1 signatures (cms/pgp only; default false).
	AllowLegacySHA1 bool `json:"allowLegacySha1,omitempty" doc:"For cms/pgp: allow legacy SHA-1 digests (off by default)"`
}

func (sv *SignatureVerification) normalised() *SignatureVerification {
	if sv == nil {
		return nil
	}
	cp := *sv
	if cp.Policy == SigPolicyClassical {
		cp.Policy = ""
	}
	return &cp
}

func (v *checker) signatureVerification(sv *SignatureVerification) {
	if sv == nil {
		return
	}
	const p = "signatureVerification."
	switch sv.Format {
	case SigFormatFCSigV1:
		switch sv.Policy {
		case "", SigPolicyClassical, SigPolicyHybrid, SigPolicyPQ:
		default:
			v.add(p+"policy", "INVALID", "must be classical, hybrid or pq")
		}
		if sv.JWKSURL == "" && sv.TrustSecret == nil {
			v.add(p+"jwksUrl", "INVALID", "fcsig-v1 requires jwksUrl or trustSecret")
		}
		if sv.JWKSURL != "" {
			if !apiAddress(sv.JWKSURL) {
				v.add(p+"jwksUrl", "INVALID", "must be an http or https URL without credentials or fragments")
			} else if u := parseURL(sv.JWKSURL); u != nil {
				if err := CheckSourceHost(u.Hostname()); err != nil {
					v.add(p+"jwksUrl", "INVALID", "is not allowed: "+strings.TrimPrefix(err.Error(), "address not allowed: "))
				}
			}
		}
		v.require(p+"trustAsCa", !sv.TrustAsCA, "is for cms format only")
		v.require(p+"pinFingerprint", sv.PinFingerprint == "", "is for cms or pgp format only")
		v.require(p+"allowLegacySha1", !sv.AllowLegacySHA1, "is for cms or pgp format only")
		if len(sv.ExpectedIssuer) > 256 {
			v.add(p+"expectedIssuer", "INVALID", "must be at most 256 characters")
		}
		if len(sv.ExpectedPurpose) > 128 {
			v.add(p+"expectedPurpose", "INVALID", "must be at most 128 characters")
		}

	case SigFormatCMS:
		v.require(p+"policy", sv.Policy == "", "is for fcsig-v1 format only")
		v.require(p+"jwksUrl", sv.JWKSURL == "", "is for fcsig-v1 format only")
		v.require(p+"expectedIssuer", sv.ExpectedIssuer == "", "is for fcsig-v1 format only")
		v.require(p+"expectedPurpose", sv.ExpectedPurpose == "", "is for fcsig-v1 format only")
		if sv.TrustSecret == nil {
			v.add(p+"trustSecret", "NOT_NULL", "cms requires trustSecret holding PEM certificate(s) or CA roots")
		}
		if sv.PinFingerprint != "" && !hexSHA256Pattern.MatchString(sv.PinFingerprint) {
			v.add(p+"pinFingerprint", "INVALID", "must be a 64-character hex SHA-256 certificate fingerprint")
		}

	case SigFormatPGP:
		v.require(p+"policy", sv.Policy == "", "is for fcsig-v1 format only")
		v.require(p+"jwksUrl", sv.JWKSURL == "", "is for fcsig-v1 format only")
		v.require(p+"trustAsCa", !sv.TrustAsCA, "is for cms format only")
		v.require(p+"expectedIssuer", sv.ExpectedIssuer == "", "is for fcsig-v1 format only")
		v.require(p+"expectedPurpose", sv.ExpectedPurpose == "", "is for fcsig-v1 format only")
		if sv.TrustSecret == nil {
			v.add(p+"trustSecret", "NOT_NULL", "pgp requires trustSecret holding armored or binary OpenPGP public key(s)")
		}
		if sv.PinFingerprint != "" && !hexPGPFingerprint.MatchString(sv.PinFingerprint) {
			v.add(p+"pinFingerprint", "INVALID", "must be a 40-character hex OpenPGP key fingerprint")
		}

	default:
		v.add(p+"format", "INVALID", "must be fcsig-v1, cms or pgp")
		return
	}

	if sv.TrustSecret != nil {
		v.secret(p+"trustSecret", *sv.TrustSecret)
	}
	if sv.DetachedSuffix != "" {
		v.require(p+"detachedSuffix", !sv.Attached, "may not be set when attached is true")
		v.matches(p+"detachedSuffix", sv.DetachedSuffix, detachedSuffixPattern, "must start with '.' followed by 1 to 32 filename characters (e.g. .p7s, .fcsig.json, .asc)")
	}
}
