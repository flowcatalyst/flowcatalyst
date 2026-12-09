package pgp_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/filesign/pgp"
)

type pgpVectorFile struct {
	Now          string          `json:"now"`
	PublicKeyAsc string          `json:"publicKeyAsc"`
	Fingerprint  string          `json:"fingerprint"`
	Cases        []pgpVectorCase `json:"cases"`
}

type pgpVectorCase struct {
	Name            string `json:"name"`
	Inline          bool   `json:"inline"`
	PinFingerprint  string `json:"pinFingerprint"`
	SignatureBase64 string `json:"signatureBase64"`
	PayloadBase64   string `json:"payloadBase64"`
	Expect          string `json:"expect"`
}

func TestPGPConformanceVectors(t *testing.T) {
	t.Parallel()
	vecPath := filepath.Join("..", "..", "..", "..", "pkg", "fcsdk", "filesign", "testdata", "pgp.json")
	raw, err := os.ReadFile(vecPath)
	if err != nil {
		t.Fatalf("read pgp.json: %v", err)
	}
	var vf pgpVectorFile
	if err := json.Unmarshal(raw, &vf); err != nil {
		t.Fatalf("unmarshal pgp.json: %v", err)
	}
	now, err := time.Parse(time.RFC3339, vf.Now)
	if err != nil {
		t.Fatalf("parse now: %v", err)
	}
	kr, err := pgp.ParseKeyRing([]byte(vf.PublicKeyAsc))
	if err != nil {
		t.Fatalf("ParseKeyRing: %v", err)
	}

	for _, tc := range vf.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			opts := pgp.VerifyOptions{
				KeyRing:    kr,
				VerifyTime: now,
			}
			if tc.PinFingerprint != "" {
				opts.AllowedFingerprints = []string{tc.PinFingerprint}
			}

			sigBytes, err := base64.StdEncoding.DecodeString(tc.SignatureBase64)
			if err != nil {
				t.Fatalf("decode signature: %v", err)
			}
			payloadBytes, err := base64.StdEncoding.DecodeString(tc.PayloadBase64)
			if err != nil {
				t.Fatalf("decode payload: %v", err)
			}

			var (
				res     *pgp.Verified
				content []byte
			)
			if tc.Inline {
				res, content, err = pgp.VerifyInline(sigBytes, opts)
			} else {
				res, err = pgp.VerifyDetached(sigBytes, bytes.NewReader(payloadBytes), opts)
			}

			if tc.Expect == "valid" {
				if err != nil {
					t.Fatalf("expected valid, got err: %v", err)
				}
				if res.Fingerprint != vf.Fingerprint {
					t.Fatalf("fingerprint = %q, want %q", res.Fingerprint, vf.Fingerprint)
				}
				if tc.Inline && len(payloadBytes) > 0 && string(bytes.TrimSpace(content)) != string(bytes.TrimSpace(payloadBytes)) {
					t.Fatalf("content = %q, want %q", content, payloadBytes)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected failure %q, got valid", tc.Expect)
			}
			if got := pgp.ReasonOf(err); got != tc.Expect {
				t.Fatalf("reason = %q (err=%v), want %q", got, err, tc.Expect)
			}
		})
	}
}
