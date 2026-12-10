package ingestion

import (
	"testing"
	"time"
)

func validBaseDef() Definition {
	return Definition{
		Name: "SAP SFTP invoices",
		Source: Sftp{
			Host:       "sftp.partner.example",
			Port:       22,
			Directory:  "/outbox",
			Username:   "sap-export",
			Credential: SecretRef{Name: "sftp-key"},
			Every:      Duration(5 * time.Minute),
		},
		Split: None{},
		Target: Target{
			Kind:      TargetDispatchJob,
			Code:      "sap:billing:invoice:import",
			TargetURL: "https://app.partner.example/hooks/invoice",
			Pool:      "DEFAULT-POOL",
			Mode:      ModeImmediate,
			BatchSize: 100,
		},
	}
}

func TestSignatureVerification_ValidCases(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		sv   *SignatureVerification
	}{
		{
			name: "fcsig-v1 hybrid via jwks",
			sv: &SignatureVerification{
				Format:          SigFormatFCSigV1,
				Policy:          SigPolicyHybrid,
				Attached:        true,
				JWKSURL:         "https://partner.example/.well-known/file-signing-keys.json",
				ExpectedIssuer:  "https://partner.example",
				ExpectedPurpose: "invoice-export",
			},
		},
		{
			name: "fcsig-v1 classical via trustSecret detached",
			sv: &SignatureVerification{
				Format:         SigFormatFCSigV1,
				DetachedSuffix: ".fcsig.json",
				TrustSecret:    &SecretRef{Name: "partner-jwks"},
			},
		},
		{
			name: "sap cms pinned cert detached p7s",
			sv: &SignatureVerification{
				Format:         SigFormatCMS,
				DetachedSuffix: ".p7s",
				TrustSecret:    &SecretRef{Name: "sap-strust-cert"},
				PinFingerprint: "0607c1d822ada3665146b08af9ab1cf88443032571a17ecdc4f45c89e64febd4",
			},
		},
		{
			name: "sap cms ca roots attached p7m with legacy sha1",
			sv: &SignatureVerification{
				Format:          SigFormatCMS,
				Attached:        true,
				TrustSecret:     &SecretRef{Name: "sap-ca-pem"},
				TrustAsCA:       true,
				AllowLegacySHA1: true,
			},
		},
		{
			name: "openpgp detached asc with fingerprint pin",
			sv: &SignatureVerification{
				Format:         SigFormatPGP,
				DetachedSuffix: ".asc",
				TrustSecret:    &SecretRef{Name: "partner-pgp-pub"},
				PinFingerprint: "7ea62558cc69bda220a9d7db76949b03ab91e175",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			def := validBaseDef()
			def.SignatureVerification = tc.sv
			if probs := def.Validate(); len(probs) != 0 {
				t.Fatalf("expected valid, got problems: %s", probs)
			}
		})
	}
}

func TestSignatureVerification_InvalidCases(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		sv        *SignatureVerification
		wantField string
	}{
		{
			name:      "unknown format (xmldsig refused)",
			sv:        &SignatureVerification{Format: "xmldsig"},
			wantField: "signatureVerification.format",
		},
		{
			name:      "fcsig missing jwks and secret",
			sv:        &SignatureVerification{Format: SigFormatFCSigV1},
			wantField: "signatureVerification.jwksUrl",
		},
		{
			name: "fcsig plaintext http jwksUrl refused",
			sv: &SignatureVerification{
				Format:  SigFormatFCSigV1,
				JWKSURL: "http://partner.example/.well-known/jwks.json",
			},
			wantField: "signatureVerification.jwksUrl",
		},
		{
			name: "fcsig ssrf loopback https jwksUrl refused",
			sv: &SignatureVerification{
				Format:  SigFormatFCSigV1,
				JWKSURL: "https://127.0.0.1:8443/.well-known/file-signing-keys.json",
			},
			wantField: "signatureVerification.jwksUrl",
		},
		{
			name: "fcsig ssrf loopback jwksUrl refused",
			sv: &SignatureVerification{
				Format:  SigFormatFCSigV1,
				JWKSURL: "http://127.0.0.1:8080/.well-known/file-signing-keys.json",
			},
			wantField: "signatureVerification.jwksUrl",
		},
		{
			name: "fcsig ssrf cloud metadata jwksUrl refused",
			sv: &SignatureVerification{
				Format:  SigFormatFCSigV1,
				JWKSURL: "http://169.254.169.254/latest/meta-data/",
			},
			wantField: "signatureVerification.jwksUrl",
		},
		{
			name: "cms missing trustSecret",
			sv: &SignatureVerification{
				Format: SigFormatCMS,
			},
			wantField: "signatureVerification.trustSecret",
		},
		{
			name: "cms bad sha256 fingerprint",
			sv: &SignatureVerification{
				Format:         SigFormatCMS,
				TrustSecret:    &SecretRef{Name: "sap-cert"},
				PinFingerprint: "not-hex",
			},
			wantField: "signatureVerification.pinFingerprint",
		},
		{
			name: "pgp bad fingerprint length",
			sv: &SignatureVerification{
				Format:         SigFormatPGP,
				TrustSecret:    &SecretRef{Name: "pgp-pub"},
				PinFingerprint: "deadbeef",
			},
			wantField: "signatureVerification.pinFingerprint",
		},
		{
			name: "attached with detachedSuffix refused",
			sv: &SignatureVerification{
				Format:         SigFormatCMS,
				Attached:       true,
				DetachedSuffix: ".p7s",
				TrustSecret:    &SecretRef{Name: "sap-cert"},
			},
			wantField: "signatureVerification.detachedSuffix",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			def := validBaseDef()
			def.SignatureVerification = tc.sv
			probs := def.Validate()
			if len(probs) == 0 {
				t.Fatalf("expected validation error on %s, got valid", tc.wantField)
			}
			found := false
			for _, p := range probs {
				if p.Field == tc.wantField {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("expected error on %s, got: %s", tc.wantField, probs)
			}
		})
	}
}

func TestSignatureVerification_SecretBindingAndEqual(t *testing.T) {
	t.Parallel()
	def1 := validBaseDef()
	def1.SignatureVerification = &SignatureVerification{
		Format:      SigFormatFCSigV1,
		Policy:      SigPolicyClassical,
		TrustSecret: &SecretRef{Name: "partner-jwks"},
	}
	def2 := validBaseDef()
	def2.SignatureVerification = &SignatureVerification{
		Format:      SigFormatFCSigV1,
		TrustSecret: &SecretRef{Name: "partner-jwks"},
	}
	if !def1.Equal(def2) {
		t.Fatalf("expected explicit classical policy to equal omitted default")
	}

	names := DefinitionSecretNames(def1)
	if len(names) != 2 || names[0] != "sftp-key" || names[1] != "partner-jwks" {
		t.Fatalf("DefinitionSecretNames = %v, want [sftp-key partner-jwks]", names)
	}
}

func TestSignatureVerification_SourceAddressesIncludesJWKSURL(t *testing.T) {
	t.Parallel()
	const jwksURL = "https://partner.example/.well-known/file-signing-keys.json"
	def := validBaseDef()
	def.SignatureVerification = &SignatureVerification{
		Format:  SigFormatFCSigV1,
		JWKSURL: jwksURL,
	}

	addrs := sourceAddresses(def)
	found := false
	for _, a := range addrs {
		if a.field == "signatureVerification.jwksUrl" && a.value == jwksURL && len(a.hosts) == 1 && a.hosts[0] == "partner.example" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected sourceAddresses to include signatureVerification.jwksUrl=%q, got %+v", jwksURL, addrs)
	}

	// Plaintext http:// to a public host must be rejected with the https error message.
	httpDef := validBaseDef()
	httpDef.SignatureVerification = &SignatureVerification{
		Format:  SigFormatFCSigV1,
		JWKSURL: "http://partner.example/.well-known/jwks.json",
	}
	probs := httpDef.Validate()
	if len(probs) == 0 {
		t.Fatalf("expected plaintext http jwksUrl to fail validation")
	}
	matchedMsg := false
	for _, p := range probs {
		if p.Field == "signatureVerification.jwksUrl" && p.Message == "must be an https URL without credentials or fragments" {
			matchedMsg = true
			break
		}
	}
	if !matchedMsg {
		t.Fatalf("expected https-only message on signatureVerification.jwksUrl, got: %s", probs)
	}
}
