package cms_test

import (
	"bytes"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/flowcatalyst/go-sdk/filesign/cms"
)

type cmsVector struct {
	Now       string   `json:"now"`
	CertsPEM  []string `json:"certsPem"`
	CACertPEM string   `json:"caCertPem"`
	Cases     []struct {
		Name            string `json:"name"`
		Attached        bool   `json:"attached"`
		UseCA           bool   `json:"useCa"`
		AllowLegacySHA1 bool   `json:"allowLegacySha1"`
		PinSHA256       string `json:"pinSha256"`
		SignatureBase64 string `json:"signatureBase64"`
		PayloadBase64   string `json:"payloadBase64"`
		Expect          string `json:"expect"`
	} `json:"cases"`
}

func TestVectors_CMSSAP(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("..", "testdata", "cms-sap.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v cmsVector
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	now, err := time.Parse(time.RFC3339, v.Now)
	if err != nil {
		t.Fatal(err)
	}
	var pinned []*x509.Certificate
	for _, p := range v.CertsPEM {
		cs, err := cms.ParseCertificatesPEM([]byte(p))
		if err != nil {
			t.Fatal(err)
		}
		pinned = append(pinned, cs...)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(v.CACertPEM)) {
		t.Fatal("failed to parse CA cert")
	}

	for _, c := range v.Cases {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			sigBytes, err := base64.StdEncoding.DecodeString(c.SignatureBase64)
			if err != nil {
				t.Fatal(err)
			}
			opts := cms.VerifyOptions{
				VerifyTime:      now,
				AllowLegacySHA1: c.AllowLegacySHA1,
			}
			if c.UseCA {
				opts.Roots = roots
			} else {
				opts.PinnedCerts = pinned
			}
			if c.PinSHA256 != "" {
				opts.AllowedCertSHA256 = []string{c.PinSHA256}
			}

			var verifyErr error
			if c.Attached {
				_, gotPayload, err := cms.VerifyAttached(sigBytes, opts)
				verifyErr = err
				if err == nil && c.PayloadBase64 != "" {
					wantPayload, _ := base64.StdEncoding.DecodeString(c.PayloadBase64)
					if !bytes.Equal(gotPayload, wantPayload) {
						t.Fatalf("attached payload mismatch")
					}
				}
			} else {
				payload, err := base64.StdEncoding.DecodeString(c.PayloadBase64)
				if err != nil {
					t.Fatal(err)
				}
				_, verifyErr = cms.VerifyDetached(sigBytes, bytes.NewReader(payload), opts)
			}

			got := "valid"
			if verifyErr != nil {
				got = cms.ReasonOf(verifyErr)
			}
			if got != c.Expect {
				t.Fatalf("got %q (%v), want %q", got, verifyErr, c.Expect)
			}
		})
	}
}
